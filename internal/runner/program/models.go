package program

import (
	"encoding/json"
	"strings"
	"unicode"
)

const (
	maxModels             = 200
	maxModelIDBytes       = 120
	maxModelLabelBytes    = 120
	maxModelEfforts       = 16
	maxModelEffortBytes   = 40
	modelListMaxBytes     = 256 << 10
	claudeInitMaxBytes    = 4 << 20
	claudeInitMaxLines    = 50
	codexModelListMaxPage = 5
	codexModelListLimit   = 100
)

func stripModelControl(s string, replaceWithSpace bool) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), r == '\u2028', r == '\u2029':
			if replaceWithSpace {
				return ' '
			}
			return -1
		case r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069':
			return -1
		}
		return r
	}, s)
}

func cleanModelID(s string) string {
	s = strings.TrimSpace(stripModelControl(s, false))
	if s == "" || len(s) > maxModelIDBytes {
		return ""
	}
	if strings.ContainsFunc(s, unicode.IsSpace) {
		return ""
	}
	return s
}

func cleanModelLabel(s string) string {
	return sanitizeLine(stripModelControl(s, true), maxModelLabelBytes)
}

func cleanModelEfforts(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, min(len(in), maxModelEfforts))
	for _, raw := range in {
		e := strings.ToLower(strings.TrimSpace(stripModelControl(raw, false)))
		if e == "" || len(e) > maxModelEffortBytes || strings.ContainsFunc(e, unicode.IsSpace) || seen[e] {
			continue
		}
		seen[e] = true
		out = append(out, e)
		if len(out) >= maxModelEfforts {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cleanModels(in []Model) []Model {
	if len(in) == 0 {
		return nil
	}
	idxByID := make(map[string]int, len(in))
	out := make([]Model, 0, min(len(in), maxModels))
	hasDefault := false
	for _, raw := range in {
		id := cleanModelID(raw.ID)
		if id == "" {
			continue
		}
		if idx, exists := idxByID[id]; exists {
			if raw.Default && !hasDefault {
				out[idx].Default = true
				hasDefault = true
			}
			continue
		}
		if len(out) >= maxModels {
			continue
		}
		label := cleanModelLabel(raw.Label)
		if label == id {
			label = ""
		}
		isDefault := raw.Default && !hasDefault
		if isDefault {
			hasDefault = true
		}
		idxByID[id] = len(out)
		out = append(out, Model{
			ID:      id,
			Label:   label,
			Efforts: cleanModelEfforts(raw.Efforts),
			Default: isDefault,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type claudeInitModel struct {
	Value                 string   `json:"value"`
	ResolvedModel         string   `json:"resolvedModel"`
	DisplayName           string   `json:"displayName"`
	SupportedEffortLevels []string `json:"supportedEffortLevels"`
}

func parseClaudeModels(raw json.RawMessage) []Model {
	if len(raw) == 0 {
		return nil
	}
	var items []claudeInitModel
	if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return nil
	}
	var defaultResolved string
	var defaultEfforts []string
	for _, it := range items {
		if strings.TrimSpace(it.Value) == "default" {
			defaultResolved = cleanModelID(it.ResolvedModel)
			defaultEfforts = it.SupportedEffortLevels
			break
		}
	}
	out := make([]Model, 0, len(items))
	defaultMarked := false
	for _, it := range items {
		if strings.TrimSpace(it.Value) == "" || strings.TrimSpace(it.Value) == "default" {
			continue
		}
		resolved := cleanModelID(it.ResolvedModel)
		isDefault := false
		if defaultResolved != "" && !defaultMarked && (resolved == defaultResolved || cleanModelID(it.Value) == defaultResolved) {
			isDefault = true
			defaultMarked = true
		}
		out = append(out, Model{
			ID:      it.Value,
			Label:   it.DisplayName,
			Efforts: it.SupportedEffortLevels,
			Default: isDefault,
		})
	}
	if defaultResolved != "" && !defaultMarked {
		out = append([]Model{{
			ID:      defaultResolved,
			Efforts: defaultEfforts,
			Default: true,
		}}, out...)
	}
	return cleanModels(out)
}

type codexModelItem struct {
	ID                        string `json:"id"`
	Model                     string `json:"model"`
	DisplayName               string `json:"displayName"`
	Hidden                    bool   `json:"hidden"`
	IsDefault                 bool   `json:"isDefault"`
	SupportedReasoningEfforts []struct {
		ReasoningEffort string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
}

func parseCodexModels(items []codexModelItem) []Model {
	if len(items) == 0 {
		return nil
	}
	out := make([]Model, 0, len(items))
	for _, it := range items {
		if it.Hidden {
			continue
		}
		id := it.Model
		if strings.TrimSpace(id) == "" {
			id = it.ID
		}
		var efforts []string
		if len(it.SupportedReasoningEfforts) > 0 {
			efforts = make([]string, 0, len(it.SupportedReasoningEfforts))
			for _, e := range it.SupportedReasoningEfforts {
				efforts = append(efforts, e.ReasoningEffort)
			}
		}
		out = append(out, Model{
			ID:      id,
			Label:   it.DisplayName,
			Efforts: efforts,
			Default: it.IsDefault,
		})
	}
	return cleanModels(out)
}

func parseAgyModels(stdout string) []Model {
	lines := strings.Split(stdout, "\n")
	out := make([]Model, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimSpace(stripModelControl(raw, true))
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "fetching ") ||
			strings.HasPrefix(lower, "loading ") ||
			strings.HasPrefix(lower, "error:") ||
			strings.HasPrefix(lower, "available models") ||
			strings.HasPrefix(lower, "usage:") ||
			strings.HasSuffix(line, "...") {
			continue
		}
		if strings.Trim(line, "-=_") == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		id := fields[0]
		if strings.HasSuffix(id, ":") || strings.HasSuffix(id, "...") {
			continue
		}
		label := ""
		if len(fields) > 1 {
			label = strings.Join(fields[1:], " ")
		}
		out = append(out, Model{
			ID:    id,
			Label: label,
		})
	}
	return cleanModels(out)
}

func parseOpenCodeModels(stdout string) []Model {
	lines := strings.Split(stdout, "\n")
	out := make([]Model, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimSpace(stripModelControl(raw, true))
		if line == "" || strings.ContainsFunc(line, unicode.IsSpace) {
			continue
		}
		if !strings.Contains(line, "/") || strings.HasPrefix(line, "/") || strings.HasSuffix(line, "/") {
			continue
		}
		out = append(out, Model{ID: line})
	}
	return cleanModels(out)
}
