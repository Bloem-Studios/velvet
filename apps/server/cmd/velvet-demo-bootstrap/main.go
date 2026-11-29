package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/config"
	"github.com/Velvet-Project/velvet-server/internal/demo"
)

const bootstrapTimeout = 15 * time.Minute

func main() {
	if err := run(os.Args[1:]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(arguments []string) error {
	if len(arguments) != 1 || arguments[0] != "bootstrap" && arguments[0] != "serve" {
		return errors.New("usage: velvet-demo-bootstrap bootstrap|serve")
	}
	configuration, err := config.Load()
	if err != nil {
		return err
	}
	bootstrap, err := bootstrapConfig(configuration)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	result, err := demo.Bootstrap(ctx, bootstrap)
	if err != nil {
		return fmt.Errorf("bootstrap isolated demo: %w", err)
	}
	if arguments[0] == "bootstrap" {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(result)
	}
	serverPath := os.Getenv("VELVET_SERVER_PATH")
	if serverPath == "" {
		serverPath = "/velvet-server"
	}
	return syscall.Exec(serverPath, []string{serverPath}, os.Environ())
}

func bootstrapConfig(configuration config.Config) (demo.BootstrapConfig, error) {
	if configuration.DeploymentMode != "demo" {
		return demo.BootstrapConfig{}, errors.New("demo bootstrap requires VELVET_DEPLOYMENT_MODE=demo")
	}
	return demo.BootstrapConfig{DatabaseDSN: configuration.DatabaseDSN,
		DataRoot:     configuration.DemoDataRoot,
		ManifestPath: configuration.DemoCorpusManifest, CorpusRoot: configuration.DemoCorpusRoot,
		FFprobePath: configuration.FFprobePath, FFprobeConcurrency: configuration.FFprobeConcurrency,
		FFprobeTimeout: configuration.FFprobeTimeout, Timeout: bootstrapTimeout}, nil
}
