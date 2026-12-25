package runner

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderAutostartGolden(t *testing.T) {
	t.Run("linux default", func(t *testing.T) {
		got, err := RenderAutostart(AutostartConfig{
			GOOS:       "linux",
			Executable: "/home/alice/.local/bin/kura",
			RunnerDir:  "/home/alice/.config/kura/runner",
			HomeDir:    "/home/alice",
		})
		if err != nil {
			t.Fatal(err)
		}
		wantPath := filepath.Join("/home/alice", ".config", "systemd", "user", "kura-runner.service")
		if got.Path != wantPath || got.Kind != "systemd" {
			t.Fatalf("unexpected target: kind=%s path=%s", got.Kind, got.Path)
		}
		want := `# Managed by kura runner autostart
[Unit]
Description=Kura runner
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart="/home/alice/.local/bin/kura" runner
Environment="KURA_RUNNER_RESTART=1"
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
`
		if got.Content != want {
			t.Fatalf("systemd unit mismatch:\ngot:\n%s\nwant:\n%s", got.Content, want)
		}
		if !strings.Contains(got.ExtraNote, "enable-linger") {
			t.Fatalf("expected lingering note, got %q", got.ExtraNote)
		}
	})

	t.Run("linux custom dir and escaping", func(t *testing.T) {
		got, err := RenderAutostart(AutostartConfig{
			GOOS:            "linux",
			Executable:      `/opt/kura%1/bin/kura`,
			RunnerDir:       `/data/my "runner"`,
			CustomRunnerDir: true,
			HomeDir:         "/home/alice",
			XDGConfigHome:   "/xdg",
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got.Content, `ExecStart="/opt/kura%%1/bin/kura" runner`) {
			t.Fatalf("expected escaped ExecStart, got:\n%s", got.Content)
		}
		if !strings.Contains(got.Content, `Environment="KURA_RUNNER_DIR=/data/my \"runner\""`) {
			t.Fatalf("expected escaped KURA_RUNNER_DIR, got:\n%s", got.Content)
		}
		if got.Path != filepath.Join("/xdg", "systemd", "user", "kura-runner.service") {
			t.Fatalf("unexpected XDG path: %s", got.Path)
		}
	})

	t.Run("darwin default", func(t *testing.T) {
		got, err := RenderAutostart(AutostartConfig{
			GOOS:       "darwin",
			Executable: "/Users/alice/.local/bin/kura",
			RunnerDir:  "/Users/alice/Library/Application Support/kura/runner",
			HomeDir:    "/Users/alice",
		})
		if err != nil {
			t.Fatal(err)
		}
		wantPath := filepath.Join("/Users/alice", "Library", "LaunchAgents", "io.kura.runner.plist")
		if got.Path != wantPath || got.Kind != "launchd" {
			t.Fatalf("unexpected target: kind=%s path=%s", got.Kind, got.Path)
		}
		wantLog := filepath.Join("/Users/alice/Library/Application Support/kura/runner", "logs", "runner.log")
		want := `<?xml version="1.0" encoding="UTF-8"?>
<!-- Managed by kura runner autostart -->
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>io.kura.runner</string>
  <key>ProgramArguments</key>
  <array>
    <string>/Users/alice/.local/bin/kura</string>
    <string>runner</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>KURA_RUNNER_RESTART</key>
    <string>1</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>` + wantLog + `</string>
  <key>StandardErrorPath</key>
  <string>` + wantLog + `</string>
</dict>
</plist>
`
		if got.Content != want {
			t.Fatalf("launchd plist mismatch:\ngot:\n%s\nwant:\n%s", got.Content, want)
		}
	})

	t.Run("windows default", func(t *testing.T) {
		got, err := RenderAutostart(AutostartConfig{
			GOOS:        "windows",
			Executable:  `C:\Users\Alice\AppData\Local\kura\bin\kura.exe`,
			RunnerDir:   `C:\Users\Alice\AppData\Roaming\kura\runner`,
			WindowsUser: `PC\Alice`,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Kind != "schtasks" || got.Path != "Kura Runner" {
			t.Fatalf("unexpected target: kind=%s path=%s", got.Kind, got.Path)
		}
		want := `<?xml version="1.0" encoding="UTF-16"?>
<!-- Managed by kura runner autostart -->
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Managed by kura runner autostart</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>PC\Alice</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>999</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>C:\Users\Alice\AppData\Local\kura\bin\kura.exe</Command>
      <Arguments>runner</Arguments>
    </Exec>
  </Actions>
</Task>
`
		if got.Content != want {
			t.Fatalf("windows task XML mismatch:\ngot:\n%s\nwant:\n%s", got.Content, want)
		}
		if !strings.Contains(got.ExtraNote, "KURA_RUNNER_RESTART") {
			t.Fatalf("expected restart note on windows, got %q", got.ExtraNote)
		}
	})
}

func TestIsManagedAutostartContent(t *testing.T) {
	if isManagedAutostartContent("[Unit]\nDescription=User custom service\n") {
		t.Fatal("unmanaged unit must not be treated as managed")
	}
	if !isManagedAutostartContent("# " + AutostartMarker + "\n") {
		t.Fatal("managed unit should be recognized")
	}
}
