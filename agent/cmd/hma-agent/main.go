package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"hma-next-agent/internal/agent"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "--version" {
		if len(args) != 1 {
			return fmt.Errorf("unexpected version arguments")
		}
		fmt.Println(agent.Version())
		return nil
	}
	if len(args) > 0 && args[0] == "enroll" {
		return runEnroll(args[1:])
	}
	flags := flag.NewFlagSet("hma-agent", flag.ContinueOnError)
	configPath := flags.String("config", "/var/lib/hma-next-agent/config.json", "agent configuration")
	once := flags.Bool("once", false, "send a single authenticated heartbeat")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}

	config, err := agent.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	client, err := agent.NewClient(config)
	if err != nil {
		return err
	}
	stopped, err := client.IsStopped()
	if err != nil {
		return err
	}
	if stopped {
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *once {
		return client.SendHeartbeat(ctx)
	}
	client.Run(ctx, log.Default())
	return nil
}

// runEnroll reads the short-lived code on stdin, not from argv or environment.
func runEnroll(args []string) error {
	flags := flag.NewFlagSet("enroll", flag.ContinueOnError)
	managerURL := flags.String("manager", "", "Manager HTTPS origin")
	caPath := flags.String("ca", "/etc/hma-next-agent/ca.pem", "Manager CA certificate")
	name := flags.String("name", "", "Linux hostname")
	ip := flags.String("ip", "", "Linux IP address")
	configPath := flags.String("config", "/var/lib/hma-next-agent/config.json", "Agent configuration output")
	tokenPath := flags.String("token-file", "/var/lib/hma-next-agent/token", "private Agent token output")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected enrollment arguments")
	}
	code, err := bufio.NewReader(io.LimitReader(os.Stdin, 128)).ReadString('\n')
	if err != nil && err != io.EOF {
		return fmt.Errorf("read pairing code: %w", err)
	}
	code = strings.TrimSpace(code)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return agent.Enroll(ctx, agent.EnrollmentOptions{
		ManagerURL: *managerURL,
		CAFile:     *caPath,
		Code:       code,
		Name:       *name,
		IP:         *ip,
		ConfigFile: *configPath,
		TokenFile:  *tokenPath,
	})
}
