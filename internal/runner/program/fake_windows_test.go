//go:build windows

package program

func fakeLeaderObeysChildIgnores() int { return 2 }
func fakeNormalExitBgChild() int       { return 2 }
func fakeSetsidOrphan() int            { return 2 }
func killPID(_ int)                    {}
