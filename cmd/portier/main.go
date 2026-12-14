// Command portier is the local app supervisor: one origin per app, one Unix
// socket to the app, one CLI and one PWA control path.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/TheFranconianCoder/portier/internal/app"
	"github.com/TheFranconianCoder/portier/internal/config"
	"github.com/TheFranconianCoder/portier/internal/control"
	"github.com/TheFranconianCoder/portier/internal/logging"
	"github.com/TheFranconianCoder/portier/internal/manifest"
	"github.com/TheFranconianCoder/portier/internal/openurl"
	"github.com/TheFranconianCoder/portier/internal/platform"
	"github.com/TheFranconianCoder/portier/internal/version"
)

var configPath string

func main() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

var rootCmd = &cobra.Command{
	Use:           "portier",
	Short:         "Local app supervisor and origin proxy",
	Long:          "Portier owns one loopback origin per app, starts apps on demand and proxies HTTP over their Unix socket.",
	SilenceUsage:  true,
	SilenceErrors: true,
	CompletionOptions: cobra.CompletionOptions{
		DisableDefaultCmd: true,
	},
}

func init() {
	rootCmd.PersistentFlags().StringVar(&configPath, "config", "", "config file (default: $XDG_CONFIG_HOME/portier/config.yaml)")
	rootCmd.AddCommand(
		serveCmd(),
		installCmd(),
		uninstallCmd(),
		restartCmd(),
		statusCmd(),
		listCmd(),
		registerCmd(),
		unregisterCmd(),
		startCmd(),
		stopCmd(),
		restartAppCmd(),
		logsCmd(),
		topCmd(),
		doctorCmd(),
		versionCmd(),
	)
}

func serveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Run the daemon in the foreground",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, path, err := config.Load(configPath)
			if err != nil {
				return err
			}
			daemonLog, _ := config.DaemonLog()
			log, closeLog, err := logging.Setup(cfg.LogLevel, daemonLog)
			if err != nil {
				return err
			}
			defer func() { _ = closeLog() }()

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			manager, err := app.New(cfg, path, log)
			if err != nil {
				return err
			}
			return manager.Run(ctx)
		},
	}
}

func installCmd() *cobra.Command {
	var binary string
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install portier as a per-user login agent",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			exe := binary
			if exe == "" {
				var err error
				exe, err = os.Executable()
				if err != nil {
					return err
				}
			}
			exe, err := filepath.Abs(exe)
			if err != nil {
				return err
			}
			if isVersionedMisePath(exe) {
				fmt.Fprintf(os.Stderr, "warning: the service points at a versioned mise path; after `mise upgrade portier`, run `portier install` again\n")
			}
			path := configPath
			if path == "" {
				path, err = config.DefaultPath()
				if err != nil {
					return err
				}
			}
			if err := config.WriteDefault(path); err != nil {
				return err
			}
			if err := platform.Install(exe, path); err != nil {
				return err
			}
			fmt.Printf("portier installed\n  binary: %s\n  config: %s\n", exe, path)
			socket, _ := config.ControlSocket()
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) && !control.IsRunning(socket) {
				time.Sleep(100 * time.Millisecond)
			}
			if control.IsRunning(socket) {
				fmt.Println("agent is running")
			} else {
				fmt.Println("agent is installed but not answering yet; check `portier status`")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&binary, "binary", "", "binary to install (default: the running executable)")
	return cmd
}

func uninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Remove the per-user login agent",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := platform.Uninstall(); err != nil {
				return err
			}
			fmt.Println("portier uninstalled")
			return nil
		},
	}
}

func restartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restart",
		Short: "Restart the installed login agent",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := platform.Restart(); err != nil {
				return err
			}
			fmt.Println("portier restarted")
			return nil
		},
	}
}

func statusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status [name]",
		Short: "Show the daemon or one app",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := newClient()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			if len(args) == 1 {
				app, err := client.Get(ctx, args[0])
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(app)
				}
				printApp(app)
				return nil
			}
			apps, err := client.List(ctx)
			if err != nil {
				return err
			}
			daemonVersion, _ := client.Version(ctx)
			if asJSON {
				return printJSON(map[string]any{"version": daemonVersion, "apps": apps})
			}
			fmt.Printf("portier %s (%d apps)\n", daemonVersion, len(apps))
			printTable(apps)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func listCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List registered apps",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := newClient()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			apps, err := client.List(ctx)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(apps)
			}
			printTable(apps)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func registerCmd() *cobra.Command {
	var (
		manifestPath    string
		name            string
		command         string
		cwd             string
		mode            string
		transport       string
		health          string
		quit            string
		openPath        string
		ip              string
		port            int
		args            []string
		env             []string
		open            bool
		asJSON          bool
		miseFlag        bool
		miseTool        string
		miseDir         string
		miseBin         string
		miseDataDir     string
		miseConfigDir   string
		miseGlobalConf  string
		miseAutoInstall bool
	)
	cmd := &cobra.Command{
		Use:   "register",
		Short: "Register an app and start it once",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, _, err := config.Load(configPath)
			if err != nil {
				return err
			}
			var item manifest.Manifest
			switch {
			case manifestPath != "":
				item, err = manifest.Load(manifestPath, cfg)
				if err != nil {
					return err
				}
			case name != "" || command != "" || miseFlag:
				item = manifest.Manifest{Name: name, Command: command}
			default:
				return errors.New("register needs --manifest or --name and --command or --mise")
			}
			if cmd.Flags().Changed("name") {
				item.Name = name
			}
			if cmd.Flags().Changed("command") {
				item.Command = command
			}
			if cmd.Flags().Changed("cwd") {
				item.Cwd = cwd
			}
			if cmd.Flags().Changed("mode") {
				item.Mode = mode
			}
			if cmd.Flags().Changed("transport") {
				item.Transport = transport
			}
			if cmd.Flags().Changed("health") {
				item.Health = health
			}
			if cmd.Flags().Changed("quit") {
				item.Quit = quit
			}
			if cmd.Flags().Changed("open-path") {
				item.OpenPath = openPath
			}
			if cmd.Flags().Changed("arg") {
				item.Args = args
			}
			if cmd.Flags().Changed("env") {
				item.Env = map[string]string{}
				for _, entry := range env {
					key, value, ok := strings.Cut(entry, "=")
					if !ok || strings.TrimSpace(key) == "" {
						return fmt.Errorf("invalid --env %q: want KEY=VALUE", entry)
					}
					item.Env[key] = value
				}
			}
			if miseFlag {
				if cmd.Flags().Changed("command") && strings.TrimSpace(command) != "" {
					return errors.New("--command and --mise are mutually exclusive")
				}
				if item.Mise == nil {
					item.Mise = &manifest.Mise{}
				}
				item.Command = ""
			}
			if item.Mise != nil {
				if cmd.Flags().Changed("mise-tool") {
					item.Mise.Tool = miseTool
				}
				if cmd.Flags().Changed("mise-dir") {
					item.Mise.Dir = miseDir
				}
				if cmd.Flags().Changed("mise-bin") {
					item.Mise.Bin = miseBin
				}
				if cmd.Flags().Changed("mise-data-dir") {
					item.Mise.DataDir = miseDataDir
				}
				if cmd.Flags().Changed("mise-config-dir") {
					item.Mise.ConfigDir = miseConfigDir
				}
				if cmd.Flags().Changed("mise-global-config") {
					item.Mise.GlobalConfig = miseGlobalConf
				}
				if cmd.Flags().Changed("mise-auto-install") {
					item.Mise.AutoInstall = miseAutoInstall
				}
			}
			if cmd.Flags().Changed("ip") || cmd.Flags().Changed("port") {
				host := ip
				if host == "" {
					host = cfg.DefaultIP
				}
				item.Origin = net.JoinHostPort(host, strconv.Itoa(port))
			}
			item.ApplyDefaults(cfg)
			if item.Mise != nil {
				if item.Mise.Bin == "" {
					found, lookErr := exec.LookPath("mise")
					if lookErr != nil {
						return fmt.Errorf("--mise needs mise on PATH: %w", lookErr)
					}
					item.Mise.Bin = found
				}
				if abs, absErr := filepath.Abs(item.Mise.Bin); absErr == nil {
					item.Mise.Bin = abs
				}
				if item.Mise.Dir != "" {
					if abs, absErr := filepath.Abs(item.Mise.Dir); absErr == nil {
						item.Mise.Dir = abs
					}
				}
				if item.Mise.DataDir == "" {
					item.Mise.DataDir = os.Getenv("MISE_DATA_DIR")
				}
				if item.Mise.ConfigDir == "" {
					item.Mise.ConfigDir = os.Getenv("MISE_CONFIG_DIR")
				}
				if item.Mise.GlobalConfig == "" {
					item.Mise.GlobalConfig = os.Getenv("MISE_GLOBAL_CONFIG_FILE")
				}
			}
			if err := item.Validate(cfg); err != nil {
				return err
			}
			if item.Mise == nil && isVersionedMisePath(item.Command) {
				fmt.Fprintf(os.Stderr, "warning: %s is a versioned mise path; use --mise so updates follow\n", item.Command)
			}
			if err := validateMise(item); err != nil {
				return err
			}

			client, err := ensureClient()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), cfg.StartTimeout.D()+15*time.Second)
			defer cancel()
			before, _ := client.Get(ctx, item.Name)
			registered, err := client.Register(ctx, control.RegisterRequest{Manifest: item})
			if err != nil {
				return err
			}
			if before.Origin != "" && before.Origin != registered.Origin {
				fmt.Fprintf(os.Stderr, "warning: origin changed from %s to %s; install the PWA again from the new origin\n", before.Origin, registered.Origin)
			}
			if asJSON {
				if err := printJSON(registered); err != nil {
					return err
				}
			} else {
				fmt.Printf("%s %s %s\n", registered.Name, registered.State, registered.Origin)
			}
			if registered.State != "ready" {
				if registered.LastError != "" {
					return fmt.Errorf("app registered but not ready: %s", registered.LastError)
				}
				return fmt.Errorf("app registered but not ready: %s", registered.State)
			}
			if open {
				url := item.URL(registered.Origin)
				if err := openurl.Open(url); err != nil {
					fmt.Fprintf(os.Stderr, "warning: registered, but could not open %s: %v\n", url, err)
				} else {
					fmt.Fprintf(os.Stderr, "opened %s\n", url)
				}
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&manifestPath, "manifest", "", "manifest file")
	flags.StringVar(&name, "name", "", "app name")
	flags.StringVar(&command, "command", "", "absolute path to the app binary")
	flags.StringArrayVar(&args, "arg", nil, "argument to pass to the app (repeatable)")
	flags.StringVar(&cwd, "cwd", "", "working directory")
	flags.StringVar(&mode, "mode", "lazy", "lazy or eager")
	flags.StringVar(&transport, "transport", "auto", "auto, unix or tcp")
	flags.StringVar(&health, "health", "/api/v1/status", "readiness path")
	flags.StringVar(&quit, "quit", "/api/v1/quit", "graceful shutdown path")
	flags.StringVar(&openPath, "open-path", "/", "path opened after registration")
	flags.StringVar(&ip, "ip", "", "origin IP (default: config default_ip)")
	flags.IntVar(&port, "port", 0, "origin port (0 allocates from the configured range)")
	flags.StringArrayVar(&env, "env", nil, "environment KEY=VALUE (repeatable)")
	flags.BoolVar(&open, "open", true, "open the plain URL after registration")
	flags.BoolVar(&asJSON, "json", false, "print the registered app as JSON")
	flags.BoolVar(&miseFlag, "mise", false, "run the app through mise exec")
	flags.StringVar(&miseTool, "mise-tool", "", "mise tool/executable name (default: --name)")
	flags.StringVar(&miseDir, "mise-dir", "", "mise config directory (optional)")
	flags.StringVar(&miseBin, "mise-bin", "", "mise binary (default: lookpath)")
	flags.StringVar(&miseDataDir, "mise-data-dir", "", "MISE_DATA_DIR")
	flags.StringVar(&miseConfigDir, "mise-config-dir", "", "MISE_CONFIG_DIR")
	flags.StringVar(&miseGlobalConf, "mise-global-config", "", "MISE_GLOBAL_CONFIG_FILE")
	flags.BoolVar(&miseAutoInstall, "mise-auto-install", false, "allow mise to install a missing tool at start")
	return cmd
}

func validateMise(item manifest.Manifest) error {
	if item.Mise == nil {
		return nil
	}
	mise := item.Mise
	if mise.Bin == "" {
		return errors.New("mise.bin is empty")
	}
	dir := mise.Dir
	if dir == "" {
		dir = item.Cwd
	}
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	args := make([]string, 0, 4)
	if dir != "" {
		args = append(args, "-C", dir)
	}
	args = append(args, "which", mise.Tool)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, mise.Bin, args...)
	cmd.Env = os.Environ()
	for key, value := range mise.Env() {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	out, err := cmd.CombinedOutput()
	detail := strings.TrimSpace(string(out))
	if err != nil {
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("mise tool %q is not installed in %s: %s", mise.Tool, dir, detail)
	}
	fmt.Fprintf(os.Stderr, "mise: %s -> %s\n", mise.Tool, detail)
	return nil
}

func isVersionedMisePath(path string) bool {
	slashed := filepath.ToSlash(path)
	return strings.Contains(slashed, "/mise/installs/") || strings.Contains(slashed, "/.local/share/mise/installs/")
}

func unregisterCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unregister NAME",
		Short: "Stop and remove an app registration",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := newClient()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			if err := client.Unregister(ctx, args[0]); err != nil {
				return err
			}
			fmt.Printf("%s unregistered\n", args[0])
			return nil
		},
	}
}

func startCmd() *cobra.Command {
	return appAction("start", "Start an app", func(c *control.Client, ctx context.Context, name string) error { return c.Start(ctx, name) })
}
func stopCmd() *cobra.Command {
	return appAction("stop", "Stop an app", func(c *control.Client, ctx context.Context, name string) error { return c.Stop(ctx, name) })
}
func restartAppCmd() *cobra.Command {
	return appAction("restart-app", "Restart an app", func(c *control.Client, ctx context.Context, name string) error { return c.Restart(ctx, name) })
}

func appAction(use, short string, action func(*control.Client, context.Context, string) error) *cobra.Command {
	return &cobra.Command{
		Use:   use + " NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := newClient()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			if err := action(client, ctx, args[0]); err != nil {
				return err
			}
			fmt.Printf("%s %s\n", use, args[0])
			return nil
		},
	}
}

func logsCmd() *cobra.Command {
	var lines int
	var follow bool
	cmd := &cobra.Command{
		Use:   "logs NAME",
		Short: "Print an app's log",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.ContainsAny(args[0], `/\`) || args[0] == "." || args[0] == ".." {
				return fmt.Errorf("invalid app name %q", args[0])
			}
			dir, err := config.LogDir()
			if err != nil {
				return err
			}
			path := filepath.Join(dir, args[0]+".log")
			if follow {
				ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
				defer stop()
				return followLog(ctx, path, lines)
			}
			return printLog(path, lines)
		},
	}
	cmd.Flags().IntVarP(&lines, "lines", "n", 200, "number of lines to print")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "follow the log")
	return cmd
}

func topCmd() *cobra.Command {
	var interval time.Duration
	cmd := &cobra.Command{
		Use:   "top",
		Short: "Live table of registered apps",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if interval <= 0 {
				return errors.New("--interval must be positive")
			}
			socket, err := config.ControlSocket()
			if err != nil {
				return err
			}
			client := control.NewClient(socket)
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			if !isTerminal(os.Stdout) {
				listCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				apps, listErr := client.List(listCtx)
				cancel()
				if listErr != nil {
					fmt.Printf("portier is not running\n\n%v\n", listErr)
					return nil
				}
				fmt.Print(tableText(apps))
				if len(apps) == 0 {
					fmt.Println("(no apps registered)")
				}
				return nil
			}

			// One alternate screen for the whole session: the terminal keeps
			// the old frame out of scrollback and only the changed cells flicker,
			// not the entire screen.
			fmt.Print("\033[?1049h\033[?25l\033[H\033[2J")
			defer fmt.Print("\033[?25h\033[?1049l")

			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				listCtx, listCancel := context.WithTimeout(ctx, 3*time.Second)
				apps, listErr := client.List(listCtx)
				listCancel()
				frame := topFrame(apps, listErr, interval)
				fmt.Print(frame)
				select {
				case <-ctx.Done():
					return nil
				case <-ticker.C:
				}
			}
		},
	}
	cmd.Flags().DurationVar(&interval, "interval", time.Second, "refresh interval")
	return cmd
}

func doctorCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the daemon, manifests, sockets and service",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			socket, err := config.ControlSocket()
			if err != nil {
				return err
			}
			client := control.NewClient(socket)
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Second)
			defer cancel()
			report, err := client.Doctor(ctx)
			if err != nil {
				fmt.Println("daemon: FAIL")
				fmt.Printf("  %v\n", err)
				if installed, path := platform.Installed(); installed {
					fmt.Printf("  unit: %s\n", path)
				} else {
					fmt.Println("  unit: not installed (run portier install)")
				}
				return err
			}
			report.Checks = append(report.Checks, versionCheck(report.Version))
			report.Checks = append(report.Checks, binaryCheck(report))
			if installed, path := platform.Installed(); installed {
				report.Checks = append(report.Checks, control.Check{Name: "service", OK: true, Detail: path})
			} else {
				report.Checks = append(report.Checks, control.Check{Name: "service", OK: false, Detail: "not installed (run portier install)"})
			}
			if asJSON {
				return printJSON(report)
			}
			fmt.Printf("portier %s · transport %s\n", report.Version, report.Transport)
			for _, check := range report.Checks {
				mark := "ok"
				if !check.OK {
					mark = "FAIL"
				}
				fmt.Printf("  %-4s %-16s %s\n", mark, check.Name, check.Detail)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Println(version.Full())
		},
	}
}

// ensureClient starts an installed agent once. A tool's install calls
// `portier register` right after boot or after an update; the agent may be
// installed but not yet running. Starting it is native and prompt-free.
func ensureClient() (*control.Client, error) {
	client, err := newClient()
	if err == nil {
		return client, nil
	}
	if installed, _ := platform.Installed(); !installed {
		return nil, err
	}
	if restartErr := platform.Restart(); restartErr != nil {
		return nil, err
	}
	socket, socketErr := config.ControlSocket()
	if socketErr != nil {
		return nil, err
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if control.IsRunning(socket) {
			return control.NewClient(socket), nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, err
}

func newClient() (*control.Client, error) {
	socket, err := config.ControlSocket()
	if err != nil {
		return nil, err
	}
	if !control.IsRunning(socket) {
		return nil, fmt.Errorf("portier is not running (socket %s); run `portier install` or `portier serve`", socket)
	}
	return control.NewClient(socket), nil
}

func printTable(apps []control.AppStatus) {
	fmt.Print(tableText(apps))
}

func tableText(apps []control.AppStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-20s %-6s %-9s %-24s %7s %-5s %5s %6s\n", "NAME", "MODE", "STATE", "ORIGIN", "PID", "TRANSPORT", "ACTIVE", "RESTARTS")
	for _, app := range apps {
		pid := "-"
		if app.PID > 0 {
			pid = strconv.Itoa(app.PID)
		}
		fmt.Fprintf(&b, "%-20s %-6s %-9s %-24s %7s %-5s %5d %6d\n",
			app.Name, app.Mode, app.State, app.Origin, pid, app.Transport, app.Active, app.Restarts)
	}
	return b.String()
}

// topFrame redraws in place: move home, overwrite every line with an
// erase-to-end-of-line, and clear the tail once. It never clears the whole
// screen, which is what made the first version flicker.
func topFrame(apps []control.AppStatus, listErr error, interval time.Duration) string {
	var b strings.Builder
	b.WriteString("\033[H")
	if listErr != nil {
		for _, line := range strings.Split(fmt.Sprintf("portier is not running\n\n%v", listErr), "\n") {
			b.WriteString(line)
			b.WriteString("\033[K\n")
		}
	} else {
		lines := strings.Split(strings.TrimRight(tableText(apps), "\n"), "\n")
		for _, line := range lines {
			b.WriteString(line)
			b.WriteString("\033[K\n")
		}
		if len(apps) == 0 {
			b.WriteString("(no apps registered)\033[K\n")
		}
	}
	// The separator line must be erased as well. A bare newline leaves the
	// previous frame's footer there when the table grows by one row.
	fmt.Fprintf(&b, "\033[K\nrefresh %s · Ctrl-C to quit\033[K\n\033[J", interval)
	return b.String()
}

func isTerminal(file *os.File) bool {
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func printApp(app control.AppStatus) {
	fmt.Printf("%s\n", app.Name)
	fmt.Printf("  origin    %s\n", app.Origin)
	fmt.Printf("  mode      %s\n", app.Mode)
	fmt.Printf("  state     %s\n", app.State)
	fmt.Printf("  transport %s\n", app.Transport)
	if app.PID > 0 {
		fmt.Printf("  pid       %d\n", app.PID)
	}
	if app.AppVersion != "" {
		fmt.Printf("  version   %s\n", app.AppVersion)
	}
	if app.LastError != "" {
		fmt.Printf("  error     %s\n", app.LastError)
	}
	if app.LogPath != "" {
		fmt.Printf("  log       %s\n", app.LogPath)
	}
}

func printJSON(value any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

func printLog(path string, lines int) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	all, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	parts := strings.Split(strings.TrimRight(string(all), "\n"), "\n")
	if lines > 0 && len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	fmt.Println(strings.Join(parts, "\n"))
	return nil
}

func followLog(ctx context.Context, path string, lines int) error {
	if err := printLog(path, lines); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadString('\n')
		if line != "" {
			fmt.Print(line)
		}
		if errors.Is(err, io.EOF) {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(250 * time.Millisecond):
			}
			continue
		}
		if err != nil {
			return err
		}
	}
}

// binaryCheck catches a daemon that still runs the previous build. Version
// strings are often "dev", so compare the executable path and the file's
// modification time with the daemon's start time instead.
func binaryCheck(report control.DoctorReport) control.Check {
	cli, err := os.Executable()
	if err != nil {
		return control.Check{Name: "binary", OK: true, Detail: "unknown"}
	}
	daemon := strings.TrimSpace(report.Executable)
	if daemon == "" {
		// Older daemons do not report their executable. That is exactly the
		// case where the running build can be older than the CLI.
		return control.Check{
			Name:   "binary",
			OK:     false,
			Detail: "daemon did not report its executable (older build): run portier restart",
		}
	}
	if daemon != cli {
		return control.Check{
			Name:   "binary",
			OK:     false,
			Detail: fmt.Sprintf("daemon %s, CLI %s: use one binary for both (portier install)", daemon, cli),
		}
	}
	if info, statErr := os.Stat(daemon); statErr == nil && !report.StartedAt.IsZero() && info.ModTime().After(report.StartedAt) {
		return control.Check{
			Name:   "binary",
			OK:     false,
			Detail: fmt.Sprintf("%s was rebuilt after the daemon started: run portier restart", daemon),
		}
	}
	return control.Check{Name: "binary", OK: true, Detail: cli}
}

func versionCheck(running string) control.Check {
	if running == version.String() {
		return control.Check{Name: "version", OK: true, Detail: running}
	}
	return control.Check{
		Name:   "version",
		OK:     false,
		Detail: fmt.Sprintf("daemon %s, binary %s: run portier restart", running, version.String()),
	}
}
