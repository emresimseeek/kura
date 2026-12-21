package files

import (
	"context"
	"errors"
	"io/fs"
	"time"
)

type CopyResult struct {
	Copied int
	Bytes  int64
	// Present files were at the destination already, with the same size.
	Present int
	// Damaged files do not match their hash and were not copied.
	Damaged []string
}

// Copy adds the blobs of one store to another. It deletes nothing, and a
// repeated call copies only what is still missing.
func Copy(ctx context.Context, from, to *Store) (CopyResult, error) {
	var out CopyResult
	present := map[string]int64{}
	err := to.List(ctx, func(sha string, _ time.Time, size int64) error {
		present[sha] = size
		return nil
	})
	if err != nil {
		return out, err
	}
	err = from.List(ctx, func(sha string, _ time.Time, size int64) error {
		if have, ok := present[sha]; ok && have == size {
			out.Present++
			return nil
		}
		in, err := from.Open(ctx, sha)
		if errors.Is(err, fs.ErrNotExist) {
			// Removed since it was listed.
			return nil
		}
		if err != nil {
			return err
		}
		defer in.Close()
		blob, err := to.SaveAs(ctx, sha, in)
		if errors.Is(err, ErrDamaged) {
			out.Damaged = append(out.Damaged, sha)
			return nil
		}
		if err != nil {
			return err
		}
		out.Copied++
		out.Bytes += blob.Size
		return nil
	})
	return out, err
}
