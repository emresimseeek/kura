package update

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Version is a parsed semantic version (without leading v).
type Version struct {
	Major int
	Minor int
	Patch int
	Pre   []string
}

var (
	gitDescribeSuffix = regexp.MustCompile(`(-[0-9]+-g[0-9a-f]+)?(-dirty)?$`)
	digitsOnly        = regexp.MustCompile(`^[0-9]+$`)
	preIdentRe        = regexp.MustCompile(`^[0-9A-Za-z-]+$`)
)

// String formats v without a leading v.
func (v Version) String() string {
	base := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if len(v.Pre) == 0 {
		return base
	}
	return base + "-" + strings.Join(v.Pre, ".")
}

// IsPreRelease reports whether v has a pre-release suffix.
func (v Version) IsPreRelease() bool { return len(v.Pre) > 0 }

// ParseVersion parses a strict semantic version with an optional leading v.
// Build metadata (+...) is rejected.
func ParseVersion(raw string) (Version, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if s == "" || strings.Contains(s, "+") {
		return Version{}, false
	}
	core, preRaw, hasPre := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return Version{}, false
	}
	var nums [3]int
	for i, p := range parts {
		if !digitsOnly.MatchString(p) || (len(p) > 1 && p[0] == '0') {
			return Version{}, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return Version{}, false
		}
		nums[i] = n
	}
	v := Version{Major: nums[0], Minor: nums[1], Patch: nums[2]}
	if hasPre {
		if preRaw == "" {
			return Version{}, false
		}
		idents := strings.Split(preRaw, ".")
		for _, id := range idents {
			if id == "" || !preIdentRe.MatchString(id) {
				return Version{}, false
			}
			if digitsOnly.MatchString(id) && len(id) > 1 && id[0] == '0' {
				return Version{}, false
			}
		}
		v.Pre = idents
	}
	return v, true
}

// IsReleaseVersion reports whether raw is a stable X.Y.Z release version
// (optional leading v, no pre-release, no dev or git-describe suffix).
func IsReleaseVersion(raw string) bool {
	v, ok := ParseVersion(raw)
	return ok && !v.IsPreRelease()
}

// IsDevBuild reports whether raw represents a development or non-release build.
func IsDevBuild(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || s == "dev" || s == "(devel)" {
		return true
	}
	if strings.HasSuffix(s, "-dirty") {
		return true
	}
	if stripped := gitDescribeSuffix.ReplaceAllString(s, ""); stripped != s {
		return true
	}
	_, ok := ParseVersion(s)
	return !ok
}

// Compare compares two semantic versions according to SemVer precedence.
func (v Version) Compare(o Version) int {
	if c := cmp.Compare(v.Major, o.Major); c != 0 {
		return c
	}
	if c := cmp.Compare(v.Minor, o.Minor); c != 0 {
		return c
	}
	if c := cmp.Compare(v.Patch, o.Patch); c != 0 {
		return c
	}
	switch {
	case len(v.Pre) == 0 && len(o.Pre) == 0:
		return 0
	case len(v.Pre) == 0:
		return 1
	case len(o.Pre) == 0:
		return -1
	}
	for i := range min(len(v.Pre), len(o.Pre)) {
		a, b := v.Pre[i], o.Pre[i]
		if a == b {
			continue
		}
		aNum, bNum := digitsOnly.MatchString(a), digitsOnly.MatchString(b)
		switch {
		case aNum && bNum:
			ai, _ := strconv.Atoi(a)
			bi, _ := strconv.Atoi(b)
			return cmp.Compare(ai, bi)
		case aNum:
			return -1
		case bNum:
			return 1
		default:
			return strings.Compare(a, b)
		}
	}
	return cmp.Compare(len(v.Pre), len(o.Pre))
}

// TargetDecision describes whether an update should proceed, skip, or fail.
type TargetDecision struct {
	Version string // normalized X.Y.Z without leading v
	Skip    bool   // true when nothing should be updated without treating it as an error
	Reason  string // concise human-readable explanation
}

// TargetInput holds the inputs for selecting a target version.
type TargetInput struct {
	Running          string
	ServerVersion    string
	RequestedVersion string // explicit --version (manual only)
	LatestRelease    string // newest stable release from GitHub (manual, no server)
	SkipVersion      string // version rejected by --undo (auto only)
	Auto             bool
}

// SelectTarget chooses the target version according to Kura's update rules:
// - Never a pre-release.
// - Never older than the running version.
// - Never a different major version than the server (when server version is known).
// - In automatic mode, requires a server version and respects SkipVersion from --undo.
func SelectTarget(in TargetInput) (TargetDecision, error) {
	if in.Auto && IsDevBuild(in.Running) {
		return TargetDecision{Skip: true, Reason: "development build is never updated automatically"}, nil
	}
	running, hasRunning := ParseVersion(in.Running)
	if IsDevBuild(in.Running) {
		hasRunning = false
	}

	serverVer, hasServer := Version{}, false
	if strings.TrimSpace(in.ServerVersion) != "" {
		if IsDevBuild(in.ServerVersion) {
			if in.RequestedVersion == "" {
				return TargetDecision{Skip: true, Reason: fmt.Sprintf("server runs development version %q", in.ServerVersion)}, nil
			}
			return TargetDecision{}, fmt.Errorf("server runs development version %q", in.ServerVersion)
		}
		v, ok := ParseVersion(in.ServerVersion)
		if !ok {
			return TargetDecision{}, fmt.Errorf("server reported invalid version %q", in.ServerVersion)
		}
		if v.IsPreRelease() {
			if in.RequestedVersion == "" {
				return TargetDecision{Skip: true, Reason: fmt.Sprintf("server runs pre-release %s", v)}, nil
			}
			return TargetDecision{}, fmt.Errorf("server runs pre-release %s", v)
		}
		serverVer, hasServer = v, true
	}

	var target Version
	switch {
	case strings.TrimSpace(in.RequestedVersion) != "":
		if in.Auto {
			return TargetDecision{}, fmt.Errorf("explicit version is not allowed for automatic updates")
		}
		v, ok := ParseVersion(in.RequestedVersion)
		if !ok {
			return TargetDecision{}, fmt.Errorf("invalid version %q (expected X.Y.Z)", in.RequestedVersion)
		}
		if v.IsPreRelease() {
			return TargetDecision{}, fmt.Errorf("refusing pre-release version %s", v)
		}
		if hasServer && v.Major != serverVer.Major {
			return TargetDecision{}, fmt.Errorf("version %s does not match server major version %d", v, serverVer.Major)
		}
		target = v
	case hasServer:
		target = serverVer
	case in.Auto:
		return TargetDecision{Skip: true, Reason: "no server configured for automatic update"}, nil
	case strings.TrimSpace(in.LatestRelease) != "":
		v, ok := ParseVersion(in.LatestRelease)
		if !ok || v.IsPreRelease() {
			return TargetDecision{}, fmt.Errorf("invalid release version %q", in.LatestRelease)
		}
		target = v
	default:
		return TargetDecision{}, fmt.Errorf("no target version available")
	}

	if hasRunning {
		if c := target.Compare(running); c < 0 {
			return TargetDecision{Skip: true, Reason: fmt.Sprintf("running %s is newer than %s; downgrade refused", running, target)}, nil
		} else if c == 0 {
			return TargetDecision{Skip: true, Reason: fmt.Sprintf("already at %s", running)}, nil
		}
	}

	if in.Auto && in.SkipVersion != "" {
		if skip, ok := ParseVersion(in.SkipVersion); ok && target.Compare(skip) <= 0 {
			return TargetDecision{Skip: true, Reason: fmt.Sprintf("version %s was undone; waiting for a newer release", target)}, nil
		}
	}

	return TargetDecision{Version: target.String()}, nil
}
