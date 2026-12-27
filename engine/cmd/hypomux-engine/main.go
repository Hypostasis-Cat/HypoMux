package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/diagnostic"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/gatewaysetup"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/server"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/tun"
)

var (
	version = "dev"
	commit  = "unknown"

	recoverTUN = tun.Recover

	installServiceCommand = installWindowsService
	removeServiceCommand  = removeWindowsService
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

const usage = "usage: hypomux-engine [serve|serve-pipe|service|install-service|remove-service|version|recover|diagnose|signal-tun]"

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	command := "serve"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}

	// Internal subprocess commands own their input and error formats.
	switch command {
	case "gateway-setup":
		if len(args) != 0 {
			return 2
		}
		return gatewaysetup.Run(context.Background(), stdin, stdout)
	case "multipath":
		return runMultipath(args, stdin, stdout)
	}

	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	commandUsage := "usage: hypomux-engine " + command
	var desktopPath, pipeName string
	var diagnosticConfig diagnostic.Config
	var timeoutMS, positionalArgs int
	switch command {
	case "help", "--help", "-help", "-h":
		if len(args) != 0 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		fmt.Fprintln(stdout, usage)
		return 0
	case "signal-tun":
		commandUsage += " PID"
		positionalArgs = 1
	case "install-service":
		commandUsage += " --desktop PATH"
		flags.StringVar(&desktopPath, "desktop", "", "installed HypoMux desktop executable")
	case "serve-pipe":
		commandUsage += " --pipe NAME"
		flags.StringVar(&pipeName, "pipe", "", "authenticated host pipe name")
	case "diagnose", "diagnostic":
		flags.StringVar(&diagnosticConfig.SourceIP, "src-ip", "", "source IPv4 or IPv6 address")
		flags.StringVar(&diagnosticConfig.TargetIP, "target-ip", "", "target IP address (defaults to the source address family)")
		flags.IntVar(&diagnosticConfig.Count, "count", diagnostic.DefaultCount, "number of probes")
		flags.IntVar(&timeoutMS, "timeout-ms", int(diagnostic.DefaultTimeout/time.Millisecond), "timeout per probe")
	case "serve", "service", "remove-service", "version", "--version", "-version", "recover":
	default:
		fmt.Fprintf(stderr, "unknown command %q\n", command)
		fmt.Fprintln(stderr, usage)
		return 2
	}
	// Recognize help before a string option can consume it as its value.
	for _, arg := range args {
		if arg == "--" {
			break
		}
		switch arg {
		case "--help", "-help", "-h":
			fmt.Fprintln(stdout, commandUsage)
			flags.SetOutput(stdout)
			flags.PrintDefaults()
			return 0
		}
	}
	if err := flags.Parse(args); err != nil {
		fmt.Fprintln(stderr, commandUsage)
		return 2
	}
	if flags.NArg() != positionalArgs {
		fmt.Fprintln(stderr, commandUsage)
		return 2
	}

	switch command {
	case "signal-tun":
		pid, err := strconv.ParseUint(flags.Arg(0), 10, 32)
		if err != nil || pid == 0 {
			fmt.Fprintln(stderr, "signal-tun requires a valid process ID")
			return 2
		}
		if err := tun.InterruptConsoleProcess(uint32(pid)); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	case "serve":
		return runServer(stdin, stdout, stderr)
	case "service":
		return runWindowsService(stderr, baseServerMetadata())
	case "install-service":
		if strings.TrimSpace(desktopPath) == "" {
			fmt.Fprintln(stderr, "install-service requires --desktop")
			return 2
		}
		if err := installServiceCommand(desktopPath); err != nil {
			fmt.Fprintf(stderr, "install HypoMux Core Service: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "HypoMux Core Service installed and started")
		return 0
	case "remove-service":
		if err := removeServiceCommand(); err != nil {
			fmt.Fprintf(stderr, "remove HypoMux Core Service: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "HypoMux Core Service removed")
		return 0
	case "serve-pipe":
		if pipeName == "" {
			fmt.Fprintln(stderr, "serve-pipe requires --pipe")
			return 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		connection, err := openAuthenticatedHostPipe(ctx, pipeName)
		cancel()
		if err != nil {
			fmt.Fprintf(stderr, "connect authenticated host pipe: %v\n", err)
			return 1
		}
		defer connection.Close()
		return runServer(connection, connection, stderr)
	case "version", "--version", "-version":
		fmt.Fprintf(stdout, "hypomux-engine %s (%s)\n", version, commit)
		return 0
	case "recover":
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := recoverTUN(ctx); err != nil {
			fmt.Fprintf(stderr, "recover HypoMux network state: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "HypoMux network state recovered")
		return 0
	case "diagnose", "diagnostic":
		if timeoutMS > 0 {
			diagnosticConfig.Timeout = time.Duration(min(timeoutMS, 10_000)) * time.Millisecond
		}
		result := diagnostic.Run(context.Background(), diagnosticConfig)
		if err := json.NewEncoder(stdout).Encode(result); err != nil {
			fmt.Fprintf(stderr, "encode diagnostic result: %v\n", err)
			return 1
		}
		return 0
	}
	return 2
}

func runServer(input io.Reader, output, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	engineServer := server.New(input, output, runtimeServerMetadata())
	if err := engineServer.Run(ctx); err != nil {
		fmt.Fprintf(stderr, "hypomux-engine: %v\n", err)
		return 1
	}
	return 0
}

func baseServerMetadata() server.Metadata {
	return server.Metadata{
		Name:    "hypomux-engine",
		Version: version,
		Commit:  commit,
	}
}

func runtimeServerMetadata() server.Metadata {
	metadata := baseServerMetadata()
	executable, err := os.Executable()
	if err != nil {
		return metadata
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return metadata
	}
	tunName := "sing-box"
	if runtime.GOOS == "windows" {
		tunName += ".exe"
	}
	metadata.TunExecutable = filepath.Join(filepath.Dir(executable), tunName)
	return metadata
}
