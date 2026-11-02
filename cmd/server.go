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
	"github.com/InazumaV/V2bX/node"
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

	agentMode := detectAgentMode(c, config)

	var nodes *node.Node
	var runtime *agent.Runtime
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if agentMode {
		runtime = agent.NewRuntime(c.AgentConfig, vc, c.AgentLocalOptions())
		runtime.SetCoreRestarter(func() error {
			return restartCoreForAgent(c, &vc, runtime)
		})
		runtime.SetOnAuthed(func() {
			c.AgentConfig.Mode = conf.AgentModeWSS
			persistAgentLock(config, c.AgentConfig)
		})
		runtime.StartReporter(ctx)
		go func() {
			if runErr := runtime.Run(ctx); runErr != nil && ctx.Err() == nil {
				log.WithField("err", runErr).Error("agent wss stopped")
			}
		}()
		log.WithFields(log.Fields{
			"machine_id": c.AgentConfig.MachineID,
			"api_host":   c.AgentConfig.APIHost,
			"mode":       c.AgentConfig.ResolvedMode(),
		}).Info("Agent WSS v2 enabled (panel is source of truth; UniProxy HTTP off)")
	} else {
		nodes = node.New()
		err = nodes.Start(c.NodeConfig, vc)
		if err != nil {
			log.WithField("err", err).Error("Run nodes failed")
			_ = vc.Close()
			return
		}
		log.Info("Nodes started")
	}

	xdns := os.Getenv("XRAY_DNS_PATH")
	sdns := os.Getenv("SING_DNS_PATH")
	if watch && !agentMode {
		err = c.Watch(config, xdns, sdns, func() {
			nodes.Close()
			err = vc.Close()
			if err != nil {
				log.WithField("err", err).Error("Restart node failed")
				return
			}
			vc, err = vCore.NewCore(c.CoresConfig)
			if err != nil {
				log.WithField("err", err).Error("New core failed")
				return
			}
			err = vc.Start()
			if err != nil {
				log.WithField("err", err).Error("Start core failed")
				return
			}
			log.Info("Core ", vc.Type(), " restarted")
			err = nodes.Start(c.NodeConfig, vc)
			if err != nil {
				log.WithField("err", err).Error("Run nodes failed")
				return
			}
			log.Info("Nodes restarted")
		})
		if err != nil {
			log.WithField("err", err).Error("start watch failed")
			nodes.Close()
			_ = vc.Close()
			return
		}
	}

	osSignals := make(chan os.Signal, 1)
	signal.Notify(osSignals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGUSR1)
	for {
		sig := <-osSignals
		if sig == syscall.SIGUSR1 {
			var restartErr error
			if agentMode {
				restartErr = restartCoreForAgent(c, &vc, runtime)
			} else {
				restartErr = restartCoreOnly(c, &vc, nodes)
			}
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
		if nodes != nil {
			nodes.Close()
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
