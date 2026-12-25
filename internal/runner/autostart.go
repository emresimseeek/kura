package runner

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// AutostartMarker identifies unit files, LaunchAgents, and scheduled tasks created
// by `kura runner autostart`, so `off` removes only what Kura wrote itself.
const AutostartMarker = "Managed by kura runner autostart"

const (
	systemdUnitName = "kura-runner.service"
	launchAgentName = "io.kura.runner"
	windowsTaskName = "Kura Runner"
)

// AutostartConfig describes the target OS and paths used to render or apply autostart.
type AutostartConfig struct {
	GOOS            string
	Executable      string
	RunnerDir       string
	CustomRunnerDir bool
	HomeDir         string
	XDGConfigHome   string
	WindowsUser     string
}

// AutostartArtifact is the exact unit file, plist, or Task Scheduler XML written.
type AutostartArtifact struct {
	Kind      string
	Path      string
	Content   string
	ExtraNote string
}

// AutostartStatus summarizes whether autostart is installed and managed by Kura.
type AutostartStatus struct {
	Installed bool
	Managed   bool
	Running   bool
	Path      string
	Detail    string
	Content   string
	ExtraNote string
}

// DefaultAutostartConfig fills AutostartConfig for the current machine and user.
func DefaultAutostartConfig(runnerDir string) (AutostartConfig, error) {
	exe, err := os.Executable()
	if err != nil {
		return AutostartConfig{}, fmt.Errorf("locate kura executable: %w", err)
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return AutostartConfig{}, err
	}
	home, _ := os.UserHomeDir()
	custom := strings.TrimSpace(os.Getenv("KURA_RUNNER_DIR")) != ""
	winUser := ""
	if runtime.GOOS == "windows" {
		user := strings.TrimSpace(os.Getenv("USERNAME"))
		domain := strings.TrimSpace(os.Getenv("USERDOMAIN"))
		if user != "" {
			if domain != "" {
				winUser = domain + `\` + user
			} else {
				winUser = user
			}
		}
	}
	return AutostartConfig{
		GOOS:            runtime.GOOS,
		Executable:      exe,
		RunnerDir:       filepath.Clean(runnerDir),
		CustomRunnerDir: custom,
		HomeDir:         home,
		XDGConfigHome:   strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")),
		WindowsUser:     winUser,
	}, nil
}

// RenderAutostart returns the exact autostart definition for cfg.GOOS without modifying the system.
func RenderAutostart(cfg AutostartConfig) (AutostartArtifact, error) {
	if strings.TrimSpace(cfg.Executable) == "" {
		return AutostartArtifact{}, errors.New("executable path is required")
	}
	goos := cfg.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	switch goos {
	case "linux":
		return renderSystemdUnit(cfg), nil
	case "darwin":
		return renderLaunchAgent(cfg), nil
	case "windows":
		return renderWindowsTaskXML(cfg), nil
	default:
		return AutostartArtifact{}, fmt.Errorf("autostart is not supported on %s", goos)
	}
}

func renderSystemdUnit(cfg AutostartConfig) AutostartArtifact {
	base := cfg.XDGConfigHome
	if base == "" {
		base = filepath.Join(cfg.HomeDir, ".config")
	}
	unitPath := filepath.Join(base, "systemd", "user", systemdUnitName)
	var b strings.Builder
	b.WriteString("# " + AutostartMarker + "\n")
	b.WriteString("[Unit]\n")
	b.WriteString("Description=Kura runner\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString("ExecStart=" + systemdQuote(cfg.Executable) + " runner\n")
	b.WriteString(`Environment="KURA_RUNNER_RESTART=1"` + "\n")
	if cfg.CustomRunnerDir && cfg.RunnerDir != "" {
		b.WriteString("Environment=" + systemdQuote("KURA_RUNNER_DIR="+cfg.RunnerDir) + "\n")
	}
	b.WriteString("Restart=always\n")
	b.WriteString("RestartSec=5\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=default.target\n")
	return AutostartArtifact{
		Kind:      "systemd",
		Path:      unitPath,
		Content:   b.String(),
		ExtraNote: "To keep the runner active after you sign out, run: loginctl enable-linger $USER",
	}
}

func systemdQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`)
	return `"` + r.Replace(s) + `"`
}

func renderLaunchAgent(cfg AutostartConfig) AutostartArtifact {
	plistPath := filepath.Join(cfg.HomeDir, "Library", "LaunchAgents", launchAgentName+".plist")
	logPath := filepath.Join(cfg.RunnerDir, "logs", "runner.log")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString("<!-- " + AutostartMarker + " -->\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n")
	b.WriteString("<dict>\n")
	b.WriteString("  <key>Label</key>\n")
	b.WriteString("  <string>" + launchAgentName + "</string>\n")
	b.WriteString("  <key>ProgramArguments</key>\n")
	b.WriteString("  <array>\n")
	b.WriteString("    <string>" + xmlEscape(cfg.Executable) + "</string>\n")
	b.WriteString("    <string>runner</string>\n")
	b.WriteString("  </array>\n")
	b.WriteString("  <key>EnvironmentVariables</key>\n")
	b.WriteString("  <dict>\n")
	b.WriteString("    <key>KURA_RUNNER_RESTART</key>\n")
	b.WriteString("    <string>1</string>\n")
	if cfg.CustomRunnerDir && cfg.RunnerDir != "" {
		b.WriteString("    <key>KURA_RUNNER_DIR</key>\n")
		b.WriteString("    <string>" + xmlEscape(cfg.RunnerDir) + "</string>\n")
	}
	b.WriteString("  </dict>\n")
	b.WriteString("  <key>RunAtLoad</key>\n")
	b.WriteString("  <true/>\n")
	b.WriteString("  <key>KeepAlive</key>\n")
	b.WriteString("  <true/>\n")
	b.WriteString("  <key>StandardOutPath</key>\n")
	b.WriteString("  <string>" + xmlEscape(logPath) + "</string>\n")
	b.WriteString("  <key>StandardErrorPath</key>\n")
	b.WriteString("  <string>" + xmlEscape(logPath) + "</string>\n")
	b.WriteString("</dict>\n")
	b.WriteString("</plist>\n")
	return AutostartArtifact{
		Kind:    "launchd",
		Path:    plistPath,
		Content: b.String(),
	}
}

func renderWindowsTaskXML(cfg AutostartConfig) AutostartArtifact {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-16"?>` + "\n")
	b.WriteString("<!-- " + AutostartMarker + " -->\n")
	b.WriteString(`<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">` + "\n")
	b.WriteString("  <RegistrationInfo>\n")
	b.WriteString("    <Description>" + AutostartMarker + "</Description>\n")
	b.WriteString("  </RegistrationInfo>\n")
	b.WriteString("  <Triggers>\n")
	b.WriteString("    <LogonTrigger>\n")
	b.WriteString("      <Enabled>true</Enabled>\n")
	if cfg.WindowsUser != "" {
		b.WriteString("      <UserId>" + xmlEscape(cfg.WindowsUser) + "</UserId>\n")
	}
	b.WriteString("    </LogonTrigger>\n")
	b.WriteString("  </Triggers>\n")
	b.WriteString("  <Principals>\n")
	b.WriteString(`    <Principal id="Author">` + "\n")
	b.WriteString("      <LogonType>InteractiveToken</LogonType>\n")
	b.WriteString("      <RunLevel>LeastPrivilege</RunLevel>\n")
	b.WriteString("    </Principal>\n")
	b.WriteString("  </Principals>\n")
	b.WriteString("  <Settings>\n")
	b.WriteString("    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>\n")
	b.WriteString("    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>\n")
	b.WriteString("    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>\n")
	b.WriteString("    <StartWhenAvailable>true</StartWhenAvailable>\n")
	b.WriteString("    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>\n")
	b.WriteString("    <RestartOnFailure>\n")
	b.WriteString("      <Interval>PT1M</Interval>\n")
	b.WriteString("      <Count>999</Count>\n")
	b.WriteString("    </RestartOnFailure>\n")
	b.WriteString("  </Settings>\n")
	b.WriteString(`  <Actions Context="Author">` + "\n")
	b.WriteString("    <Exec>\n")
	b.WriteString("      <Command>" + xmlEscape(cfg.Executable) + "</Command>\n")
	b.WriteString("      <Arguments>runner</Arguments>\n")
	b.WriteString("    </Exec>\n")
	b.WriteString("  </Actions>\n")
	b.WriteString("</Task>\n")
	note := "Task Scheduler restarts on errors, not on clean exit, so KURA_RUNNER_RESTART is not set on Windows; restart the runner after a kura update."
	if cfg.CustomRunnerDir && cfg.RunnerDir != "" {
		note += " Set KURA_RUNNER_DIR as a user environment variable so the scheduled task uses " + cfg.RunnerDir + "."
	}
	return AutostartArtifact{
		Kind:      "schtasks",
		Path:      windowsTaskName,
		Content:   b.String(),
		ExtraNote: note,
	}
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func isManagedAutostartContent(content string) bool {
	return strings.Contains(content, AutostartMarker)
}

// EnableAutostart writes and enables the user autostart definition for this platform.
func EnableAutostart(ctx context.Context, cfg AutostartConfig) (AutostartArtifact, error) {
	return enableAutostartOS(ctx, cfg)
}

// DisableAutostart disables and removes only an autostart entry previously written by Kura.
func DisableAutostart(ctx context.Context, cfg AutostartConfig) (AutostartArtifact, error) {
	return disableAutostartOS(ctx, cfg)
}

// InspectAutostart reports whether autostart is installed, managed by Kura, and active.
func InspectAutostart(ctx context.Context, cfg AutostartConfig) (AutostartStatus, error) {
	return inspectAutostartOS(ctx, cfg)
}
