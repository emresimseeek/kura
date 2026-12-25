//go:build windows

package program

func fakeLeaderObeysChildIgnores() int { return 2 }
func fakeNormalExitBgChild() int       { return 2 }
func fakeSetsidOrphan() int            { return 2 }
func killPID(_ int)                    {}
func makeFIFO(_ string) error          { return ErrUnsupported }
func releaseFIFO(_ string) error       { return ErrUnsupported }
