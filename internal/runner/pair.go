package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

// Pair exchanges a one-time pairing code with address and saves runner.json (0600).
func Pair(ctx context.Context, dir, address, code, name, version string) (Config, error) {
	if !supported {
		return Config{}, ErrUnsupported
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return Config{}, errors.New("pairing code is empty")
	}
	norm, err := ValidateServerURL(address)
	if err != nil {
		return Config{}, err
	}
	if strings.TrimSpace(name) == "" {
		host, err := os.Hostname()
		if err == nil && host != "" {
			name = host
		} else {
			name = "runner"
		}
	}
	client, err := NewClient(norm, "", version)
	if err != nil {
		return Config{}, err
	}
	resp, err := client.Pair(ctx, PairRequest{
		Code:     code,
		Name:     strings.TrimSpace(name),
		Platform: platformName(),
		Version:  version,
	})
	if err != nil {
		return Config{}, err
	}
	if resp.Token == "" {
		return Config{}, errors.New("server returned an empty runner token")
	}
	cfg := Config{
		ServerURL:    norm,
		Token:        resp.Token,
		Name:         resp.Runner.Name,
		RunnerID:     resp.Runner.ID,
		DiskLimitGB:  DefaultDiskLimitGB,
		WorktreeDays: DefaultWorktreeDays,
	}
	if cfg.Name == "" {
		cfg.Name = strings.TrimSpace(name)
	}
	if err := SaveConfig(dir, cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// StatusReport summarizes runner pairing, disk usage, and installed programs.
type StatusReport struct {
	Dir              string
	Paired           bool
	ServerURL        string
	RunnerName       string
	RunnerID         string
	DiskUsed         int64
	DiskLimitGB      int
	BuildReady       bool
	BuildDiskUsed    int64
	BuildDiskLimitGB int
	BuildCopyHours   int
	DiskFree         uint64
	DiskTotal        uint64
	MinFreeBytes     uint64
	Programs         []ProgramReport
	ProxyBlocked     string
	ConfigError      string
}

// ProgramReport pairs a program name with its Check result.
type ProgramReport struct {
	Name   string
	Status program.Status
	Err    string
}

// Inspect gathers status information without using any model tokens.
func Inspect(ctx context.Context, dir string, programs map[string]program.Program) StatusReport {
	rep := StatusReport{
		Dir:              dir,
		DiskLimitGB:      DefaultDiskLimitGB,
		BuildDiskLimitGB: DefaultBuildDiskLimitGB,
		BuildCopyHours:   DefaultBuildCopyHours,
	}
	var cfg Config
	if loaded, err := LoadConfig(dir); err == nil {
		cfg = loaded
		rep.Paired = true
		rep.ServerURL = cfg.ServerURL
		rep.RunnerName = cfg.Name
		rep.RunnerID = cfg.RunnerID
	} else if !errors.Is(err, os.ErrNotExist) {
		rep.ConfigError = err.Error()
	}
	if st, ok := loadProxyBlockState(filepath.Join(dir, "state")); ok {
		rep.ProxyBlocked = st.Message
	}
	eff := cfg
	if st := loadDiskSettingsState(filepath.Join(dir, "state")); st.HasRemote {
		eff, _ = mergeDiskSettings(cfg, st.Remote)
	}
	rep.DiskLimitGB = eff.diskLimitGB()
	rep.BuildDiskLimitGB = eff.buildDiskLimitGB()
	rep.BuildCopyHours = eff.buildCopyHours()

	if sz, err := repo.DirSize(dir); err == nil {
		rep.DiskUsed = sz
	}
	if free, total, err := diskSpaceBytes(dir); err == nil {
		rep.DiskFree = free
		rep.DiskTotal = total
		rep.MinFreeBytes = effectiveMinFreeBytes(total, eff.MinFreeGB)
	}
	sock := strings.TrimSpace(cfg.BuildSocket)
	if sock == "" {
		sock = strings.TrimSpace(os.Getenv("KURA_BUILD_SOCKET"))
	}
	if sock == "" {
		sock = buildproto.DefaultWorkerSocket
	}
	if sock != "" {
		cli := &BuildWorkerClient{Socket: sock}
		if resp, err := cli.Health(ctx, WorkerLimits{}); err == nil {
			rep.BuildReady = true
			rep.BuildDiskUsed = resp.DiskUsed
		}
	}

	names := make([]string, 0, len(programs))
	for name := range programs {
		names = append(names, name)
	}
	sort.Strings(names)
	sandbox := program.CheckSandbox(ctx)
	checkCtx := program.WithWallProbe(program.WithWallRunnerDir(ctx, dir), sandbox)
	for _, name := range names {
		pr := ProgramReport{Name: name}
		st, err := programs[name].Check(checkCtx)
		if err != nil {
			pr.Err = singleLine(err.Error(), 200)
		} else {
			program.ApplySandbox(name, &st, sandbox)
			pr.Status = st
		}
		rep.Programs = append(rep.Programs, pr)
	}
	return rep
}

func platformName() string {
	return fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH)
}
