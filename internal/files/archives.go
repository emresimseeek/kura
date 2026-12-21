package files

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
)

const (
	minPart  = 16 << 20
	maxParts = 10_000
)

// Archives keeps large named files, such as backups, in a bucket. All names
// are directly under the prefix.
type Archives struct{ bucket *bucket }

type Archive struct {
	Name     string
	Size     int64
	Modified time.Time
}

// NewArchives does not connect yet.
func NewArchives(c S3) (*Archives, error) {
	b, err := newBucket(c)
	if err != nil {
		return nil, err
	}
	return &Archives{b}, nil
}

// Put uploads r in parts and holds one part in memory. The archive appears
// under its name when r has ended and everything has arrived, or not at all.
// size can be an estimate, and r can hold up to twice as much.
func (a *Archives) Put(ctx context.Context, name string, r io.Reader, size int64) (int64, error) {
	b, key := a.bucket, a.bucket.prefix+name
	// Whole megabytes, and the same for all parts, which some storages demand.
	buf := make([]byte, max(minPart, (size/(maxParts/2)>>20+1)<<20))
	n, last, err := fill(r, buf)
	if err != nil {
		return 0, err
	}
	if last {
		return int64(n), b.write(ctx, key, bytes.NewReader(buf[:n]), int64(n), hash(buf[:n]))
	}
	upload, err := b.client.NewMultipartUpload(ctx, b.name, key, minio.PutObjectOptions{})
	if err != nil {
		return 0, b.failure("write", err)
	}
	total, err := b.writeParts(ctx, key, upload, r, buf)
	if err != nil {
		// Also when ctx has ended: parts that stay cost money.
		late, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = b.client.AbortMultipartUpload(late, b.name, key, upload)
		return 0, err
	}
	return total, nil
}

// writeParts sends the full buffer and the rest of r, and joins the parts.
func (b *bucket) writeParts(ctx context.Context, key, upload string, r io.Reader, buf []byte) (int64, error) {
	var parts []minio.CompletePart
	var total int64
	for n, last := len(buf), false; n > 0; {
		number := len(parts) + 1
		if number > maxParts {
			return 0, errors.New("the archive grew too much while it was sent")
		}
		part, err := b.client.PutObjectPart(ctx, b.name, key, upload, number, bytes.NewReader(buf[:n]), int64(n),
			minio.PutObjectPartOptions{Sha256Hex: hash(buf[:n]), DisableContentSha256: true})
		if err != nil {
			return 0, b.failure("write", err)
		}
		parts = append(parts, minio.CompletePart{PartNumber: number, ETag: part.ETag})
		total += int64(n)
		if last {
			break
		}
		if n, last, err = fill(r, buf); err != nil {
			return 0, err
		}
	}
	_, err := b.client.CompleteMultipartUpload(ctx, b.name, key, upload, parts, minio.PutObjectOptions{})
	if err != nil {
		// The answer can get lost after the storage has finished.
		if info, failed := b.client.StatObject(ctx, b.name, key, minio.StatObjectOptions{}); failed == nil && info.Size == total {
			return total, nil
		}
	}
	return total, b.failure("write", err)
}

// fill reads until buf is full or r ends. Only a plain io.EOF is an end, so
// that a source that broke off never looks like a complete archive.
func fill(r io.Reader, buf []byte) (n int, last bool, err error) {
	for n < len(buf) && err == nil {
		var m int
		m, err = r.Read(buf[n:])
		n += m
	}
	if err == io.EOF {
		return n, true, nil
	}
	return n, false, err
}

func hash(p []byte) string {
	sum := sha256.Sum256(p)
	return hex.EncodeToString(sum[:])
}

// Open reads an archive. ctx must stay alive until it is closed.
func (a *Archives) Open(ctx context.Context, name string) (Content, error) {
	return a.bucket.read(ctx, a.bucket.prefix+name)
}

// Remove deletes an archive. A missing one is not an error.
func (a *Archives) Remove(ctx context.Context, name string) error {
	return a.bucket.delete(ctx, a.bucket.prefix+name)
}

// List returns the archives whose names begin with start, sorted by name.
func (a *Archives) List(ctx context.Context, start string) ([]Archive, error) {
	b, owner := a.bucket, false
	var out []Archive
	for o := range b.client.ListObjectsIter(ctx, b.name, minio.ListObjectsOptions{Prefix: b.prefix + start, FetchOwner: &owner}) {
		if o.Err != nil {
			return nil, b.failure("list archives", o.Err)
		}
		if name, inside := strings.CutPrefix(o.Key, b.prefix); inside && !strings.Contains(name, "/") {
			out = append(out, Archive{name, o.Size, o.LastModified})
		}
	}
	slices.SortFunc(out, func(x, y Archive) int { return cmp.Compare(x.Name, y.Name) })
	// A canceled listing ends without an error.
	return out, ctx.Err()
}

// Abort drops the parts of uploads that began before a time and were never
// finished, for names that begin with start and that mine accepts.
func (a *Archives) Abort(ctx context.Context, start string, before time.Time, mine func(name string) bool) error {
	b := a.bucket
	var errs []error
	// The channel has to be read to its end.
	for u := range b.client.ListIncompleteUploads(ctx, b.name, b.prefix+start, false) {
		if u.Err != nil {
			errs = append(errs, b.failure("list unfinished uploads", u.Err))
			continue
		}
		name, inside := strings.CutPrefix(u.Key, b.prefix)
		if !inside || !mine(name) || u.UploadID == "" || u.Initiated.IsZero() || !u.Initiated.Before(before) {
			continue
		}
		if err := b.client.AbortMultipartUpload(ctx, b.name, u.Key, u.UploadID); err != nil {
			errs = append(errs, b.failure("drop an unfinished upload", err))
		}
	}
	return errors.Join(errs...)
}
