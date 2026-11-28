package cmd

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/InazumaV/V2bX/agent"
	"github.com/InazumaV/V2bX/conf"
	vCore "github.com/InazumaV/V2bX/core"
	"github.com/InazumaV/V2bX/limiter"
	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

var (
	config string
	watch  bool
)

var serverCommand = cobra.Command{
	Use:   "server",
	Short: "Run V2bX server",
	Run:   serverHandle,
	Args:  cobra.NoArgs,
}

func init() {
	serverCommand.PersistentFlags().
		StringVarP(&config, "config", "c",
			"/etc/V2bX/config.json", "config file path")
	serverCommand.PersistentFlags().
		BoolVarP(&watch, "watch", "w",
			true, "watch file path change")
	command.AddCommand(&serverCommand)
}

func serverHandle(_ *cobra.Command, _ []string) {
	showVersion()
	c := conf.New()
	err := c.LoadFromPath(config)
	if err != nil {
		log.WithField("err", err).Error("Load config file failed")
		return
	}
	switch c.LogConfig.Level {
	case "debug":
		log.SetLevel(log.DebugLevel)
	case "info":
		log.SetLevel(log.InfoLevel)
	case "warn":
		log.SetLevel(log.WarnLevel)
	case "error":
		log.SetLevel(log.ErrorLevel)
	}
	if c.LogConfig.Output != "" {
		f, err := os.OpenFile(c.LogConfig.Output, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			log.WithField("err", err).Error("Open log file failed, using stdout instead")
		}
		log.SetOutput(f)
	}
	limiter.Init()
	log.Info("Start V2bX...")
	vc, err := vCore.NewCore(c.CoresConfig)
	if err != nil {
		log.WithField("err", err).Error("new core failed")
		return
	}
	err = vc.Start()
	if err != nil {
		log.WithField("err", err).Error("Start core failed")
		return
	}
	log.Info("Core ", vc.Type(), " started")

	if !detectAgentMode(c, config) {
		log.Error("UniProxy HTTP node mode is removed; configure Agent.ApiHost/MachineID/Token for gRPC")
		_ = vc.Close()
		return
	}

	var runtime *agent.Runtime
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runtime = agent.NewRuntime(c.AgentConfig, vc, c.AgentLocalOptions())
	runtime.SetCoreRestarter(func() error {
		return restartCoreForAgent(c, &vc, runtime)
	})
	runtime.SetOnAuthed(func() {
		c.AgentConfig.Mode = conf.AgentModeGRPC
		persistAgentLock(config, c.AgentConfig)
	})
	runtime.StartReporter(ctx)
	go func() {
		if runErr := runtime.Run(ctx); runErr != nil && ctx.Err() == nil {
			log.WithField("err", runErr).Error("agent grpc stopped")
		}
	}()
	log.WithFields(log.Fields{
		"machine_id": c.AgentConfig.MachineID,
		"api_host":   c.AgentConfig.APIHost,
		"grpc_port":  c.AgentConfig.GrpcPort,
		"mode":       c.AgentConfig.ResolvedMode(),
	}).Info("Agent gRPC v2 enabled (panel is source of truth; UniProxy HTTP removed)")

	_ = watch // config watch for UniProxy HTTP removed; panel pushes via gRPC

	osSignals := make(chan os.Signal, 1)
	signal.Notify(osSignals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGUSR1)
	for {
		sig := <-osSignals
		if sig == syscall.SIGUSR1 {
			restartErr := restartCoreForAgent(c, &vc, runtime)
			writeDNSFlushResult(dnsFlushResultPath, restartErr)
			if restartErr != nil {
				log.WithField("err", restartErr).Warn("Core-only restart failed")
			} else {
				log.Info("Core restarted (control plane kept running)")
			}
			continue
		}
		break
	}

	cancel()
	shutdownTimeout := 3 * time.Second
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		if runtime != nil {
			runtime.Close()
		}
		_ = vc.Close()
	}()
	select {
	case <-shutdownDone:
		return
	case <-time.After(shutdownTimeout):
		log.WithField("timeout", shutdownTimeout.String()).Warn("Shutdown timeout, force exit")
		os.Exit(0)
	}
}

func restartCoreForAgent(c *conf.Conf, vc *vCore.Core, runtime *agent.Runtime) error {
	if *vc != nil {
		if err := (*vc).Close(); err != nil {
			log.WithField("err", err).Warn("close old core before agent restart")
		}
	}
	next, err := vCore.NewCore(c.CoresConfig)
	if err != nil {
		return err
	}
	if err = next.Start(); err != nil {
		_ = next.Close()
		return err
	}
	*vc = next
	if runtime != nil {
		runtime.SetCore(next)
		if err := runtime.ReattachAll(); err != nil {
			return err
		}
	}
	return nil
}
