//go:build windows

package runner

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unicode/utf16"
)

func encodeUTF16LEBOM(s string) []byte {
	words := utf16.Encode([]rune(s))
	out := make([]byte, 2+len(words)*2)
	out[0] = 0xFF
	out[1] = 0xFE
	for i, w := range words {
		binary.LittleEndian.PutUint16(out[2+i*2:], w)
	}
	return out
}

func decodeSchtasksXML(raw []byte) string {
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		words := make([]uint16, (len(raw)-2)/2)
		for i := range words {
			words[i] = binary.LittleEndian.Uint16(raw[2+i*2:])
		}
		return string(utf16.Decode(words))
	}
	return string(raw)
}

func enableAutostartOS(ctx context.Context, cfg AutostartConfig) (AutostartArtifact, error) {
	art, err := RenderAutostart(cfg)
	if err != nil {
		return art, err
	}
	if out, qErr := exec.CommandContext(ctx, "schtasks", "/Query", "/TN", windowsTaskName, "/XML").Output(); qErr == nil {
		if !isManagedAutostartContent(decodeSchtasksXML(out)) {
			return art, fmt.Errorf("refusing to overwrite scheduled task %q because it was not written by kura runner autostart", windowsTaskName)
		}
	}
	tmp, err := os.CreateTemp("", "kura-runner-task-*.xml")
	if err != nil {
		return art, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(encodeUTF16LEBOM(art.Content)); err != nil {
		_ = tmp.Close()
		return art, err
	}
	if err := tmp.Close(); err != nil {
		return art, err
	}
	if out, err := exec.CommandContext(ctx, "schtasks", "/Create", "/TN", windowsTaskName, "/XML", tmpName, "/F").CombinedOutput(); err != nil {
		return art, fmt.Errorf("schtasks /Create failed: %s", singleLine(string(out), 240))
	}
	return art, nil
}

func disableAutostartOS(ctx context.Context, cfg AutostartConfig) (AutostartArtifact, error) {
	art, err := RenderAutostart(cfg)
	if err != nil {
		return art, err
	}
	out, err := exec.CommandContext(ctx, "schtasks", "/Query", "/TN", windowsTaskName, "/XML").Output()
	if err != nil {
		return art, nil
	}
	if !isManagedAutostartContent(decodeSchtasksXML(out)) {
		return art, fmt.Errorf("refusing to remove scheduled task %q because it was not written by kura runner autostart", windowsTaskName)
	}
	if delOut, delErr := exec.CommandContext(ctx, "schtasks", "/Delete", "/TN", windowsTaskName, "/F").CombinedOutput(); delErr != nil {
		return art, fmt.Errorf("schtasks /Delete failed: %s", singleLine(string(delOut), 240))
	}
	return art, nil
}

func inspectAutostartOS(ctx context.Context, cfg AutostartConfig) (AutostartStatus, error) {
	art, err := RenderAutostart(cfg)
	if err != nil {
		return AutostartStatus{}, err
	}
	st := AutostartStatus{
		Path:      windowsTaskName,
		ExtraNote: art.ExtraNote,
	}
	out, err := exec.CommandContext(ctx, "schtasks", "/Query", "/TN", windowsTaskName, "/XML").Output()
	if err != nil {
		st.Detail = "not installed"
		return st, nil
	}
	st.Installed = true
	st.Content = decodeSchtasksXML(out)
	st.Managed = isManagedAutostartContent(st.Content)
	if !st.Managed {
		st.Detail = "installed, not managed by kura runner autostart"
		return st, nil
	}
	listOut, _ := exec.CommandContext(ctx, "schtasks", "/Query", "/TN", windowsTaskName, "/FO", "LIST").Output()
	if strings.Contains(strings.ToLower(string(listOut)), "running") {
		st.Running = true
		st.Detail = "running"
	} else {
		st.Detail = "registered"
	}
	return st, nil
}
