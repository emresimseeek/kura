package runner

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderAutostartGolden(t *testing.T) {
	mustContain := func(t *testing.T, content string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(content, want) {
				t.Fatalf("missing %q in:\n%s", want, content)
			}
		}
	}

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
		mustContain(t, got.Content,
			AutostartMarker,
			`ExecStart="/home/alice/.local/bin/kura" runner`,
			`Environment="KURA_RUNNER_RESTART=1"`,
			"Restart=always",
			"RestartSec=5",
			"WantedBy=default.target",
		)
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
		mustContain(t, got.Content,
			`ExecStart="/opt/kura%%1/bin/kura" runner`,
			`Environment="KURA_RUNNER_DIR=/data/my \"runner\""`,
		)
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
		mustContain(t, got.Content,
			AutostartMarker,
			"<string>io.kura.runner</string>",
			"<string>/Users/alice/.local/bin/kura</string>",
			"<string>runner</string>",
			"<key>KURA_RUNNER_RESTART</key>\n    <string>1</string>",
			"<key>RunAtLoad</key>\n  <true/>",
			"<key>KeepAlive</key>\n  <true/>",
			"<key>StandardOutPath</key>\n  <string>"+wantLog+"</string>",
			"<key>StandardErrorPath</key>\n  <string>"+wantLog+"</string>",
		)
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
		mustContain(t, got.Content,
			AutostartMarker,
			"<LogonTrigger>",
			`<UserId>PC\Alice</UserId>`,
			"<LogonType>InteractiveToken</LogonType>",
			"<RunLevel>LeastPrivilege</RunLevel>",
			"<MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>",
			"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>",
			"<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>",
			"<StartWhenAvailable>true</StartWhenAvailable>",
			"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>",
			"<RestartOnFailure>\n      <Interval>PT1M</Interval>\n      <Count>999</Count>\n    </RestartOnFailure>",
			`<Command>C:\Users\Alice\AppData\Local\kura\bin\kura.exe</Command>`,
			"<Arguments>runner</Arguments>",
		)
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
