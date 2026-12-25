//go:build !linux

package buildworker

func testMainExtra(_ []string) bool { return false }
