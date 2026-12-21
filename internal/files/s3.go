package files

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/s3utils"
)

const (
	// s3Stall ends a transfer that makes no progress. There is no limit for a
	// whole transfer, because that depends on its size.
	s3Stall = time.Minute
	// s3Attempts applies to requests that are safe to repeat.
	s3Attempts = 4
	checkName  = ".kura-check-"
)

// S3 locates a bucket. Endpoint is a URL without a path.
type S3 struct {
	Endpoint, Bucket, Region, Prefix, AccessKeyID, SecretAccessKey string
	// PathStyle is "true" for https://host/bucket, "false" for
	// https://bucket.host and empty to decide by the endpoint.
	PathStyle string
}

// bucket keeps blobs or archives in an object storage, under a prefix that ends
// with a slash unless it is empty.
type bucket struct {
	endpoint, name, prefix string
	// client repeats failed requests. Uploads are among them, because a key
	// always gets the same content.
	client minio.Core
	// once is for deletions: a late repetition could hit a blob that was
	// stored again in the meantime.
	once *minio.Client
}

// NewS3 returns a store that keeps blobs in a bucket and temporary files in
// dir. It does not connect yet.
func NewS3(dir string, c S3) (*Store, error) {
	b, err := newBucket(c)
	if err != nil {
		return nil, err
	}
	return &Store{dir: dir, storage: b}, nil
}

func newBucket(c S3) (*bucket, error) {
	if err := s3utils.CheckValidBucketName(c.Bucket); err != nil {
		return nil, fmt.Errorf("the bucket name is not valid: %w", err)
	}
	host, secure := strings.CutPrefix(c.Endpoint, "https://")
	host = strings.TrimPrefix(host, "http://")
	transport, err := minio.DefaultTransport(secure)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return stallConn{conn}, nil
	}
	options := minio.Options{
		Creds:      credentials.NewStaticV4(c.AccessKeyID, c.SecretAccessKey, ""),
		Secure:     secure,
		Transport:  stallTransport{transport},
		Region:     c.Region,
		MaxRetries: s3Attempts,
	}
	switch c.PathStyle {
	case "true":
		options.BucketLookup = minio.BucketLookupPath
	case "false":
		options.BucketLookup = minio.BucketLookupDNS
	}
	single := options
	single.MaxRetries = 1
	client, err := minio.NewCore(host, &options)
	if err != nil {
		return nil, fmt.Errorf("object storage: %w", err)
	}
	once, err := minio.New(host, &single)
	if err != nil {
		return nil, fmt.Errorf("object storage: %w", err)
	}
	prefix := strings.Trim(c.Prefix, "/")
	if prefix != "" {
		prefix += "/"
	}
	return &bucket{endpoint: c.Endpoint, name: c.Bucket, prefix: prefix, client: *client, once: once}, nil
}

// failure explains what the storage answered to an attempt to do something.
func (b *bucket) failure(action string, err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	var res minio.ErrorResponse
	if !errors.As(err, &res) {
		return fmt.Errorf("object storage %s: cannot %s: %w", b.endpoint, action, err)
	}
	hint := ""
	switch res.Code {
	case minio.NoSuchKey:
		return fmt.Errorf("object storage: cannot %s: %w", action, fs.ErrNotExist)
	case minio.NoSuchBucket:
		hint = "the bucket does not exist, or the endpoint is another one"
	case "InvalidAccessKeyId", "SignatureDoesNotMatch":
		hint = "the access key ID or the secret access key is wrong"
	case minio.AccessDenied:
		hint = "the access key is not allowed to do this"
	case "AuthorizationHeaderMalformed", "PermanentRedirect", minio.InvalidRegion:
		hint = "the region or the endpoint does not belong to the bucket"
	}
	if hint != "" {
		hint = " (" + hint + ")"
	}
	return fmt.Errorf("object storage %s: cannot %s in the bucket %q: %w%s", b.endpoint, action, b.name, err, hint)
}

func (b *bucket) put(ctx context.Context, sha string, f *os.File, size int64) error {
	return b.write(ctx, b.prefix+key(sha), io.NewSectionReader(f, 0, size), size, sha)
}

// write uploads in one request, so the object appears complete or not at all.
// The storage compares the content with the hash.
func (b *bucket) write(ctx context.Context, name string, r io.ReadSeeker, size int64, sha string) error {
	_, err := b.client.PutObject(ctx, b.name, name, r, size, "", sha, minio.PutObjectOptions{DisableContentSha256: true})
	return b.failure("write", err)
}

type s3Object struct {
	*minio.Object
	size int64
}

func (o s3Object) Size() int64 { return o.size }

func (b *bucket) open(ctx context.Context, sha string) (Content, error) {
	return b.read(ctx, b.prefix+key(sha))
}

func (b *bucket) read(ctx context.Context, name string) (Content, error) {
	// Nothing is requested before Stat, and no content before Read, which
	// starts at the offset of the last Seek.
	object, err := b.client.Client.GetObject(ctx, b.name, name, minio.GetObjectOptions{})
	if err != nil {
		return nil, b.failure("read", err)
	}
	info, err := object.Stat()
	if err != nil {
		_ = object.Close()
		return nil, b.failure("read", err)
	}
	return s3Object{object, info.Size}, nil
}

func (b *bucket) stat(ctx context.Context, sha string) (time.Time, int64, error) {
	info, err := b.client.StatObject(ctx, b.name, b.prefix+key(sha), minio.StatObjectOptions{})
	return info.LastModified, info.Size, b.failure("read", err)
}

func (b *bucket) remove(ctx context.Context, sha string) error {
	return b.delete(ctx, b.prefix+key(sha))
}

func (b *bucket) delete(ctx context.Context, name string) error {
	err := b.failure("delete", b.once.RemoveObject(ctx, b.name, name, minio.RemoveObjectOptions{}))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// list reads page by page. Keys outside the prefix and names that are not a
// blob are never passed on.
func (b *bucket) list(ctx context.Context, fn func(sha string, modified time.Time, size int64) error) error {
	owner := false
	for o := range b.client.ListObjectsIter(ctx, b.name, minio.ListObjectsOptions{Prefix: b.prefix, Recursive: true, FetchOwner: &owner}) {
		if o.Err != nil {
			return b.failure("list files", o.Err)
		}
		name, inside := strings.CutPrefix(o.Key, b.prefix)
		sha, ok := fromKey(name)
		if !inside || !ok {
			continue
		}
		if err := fn(sha, o.LastModified, o.Size); err != nil {
			return err
		}
	}
	// A canceled listing ends without an error.
	return ctx.Err()
}

// check does everything the store needs once, with a small object of its own.
func (b *bucket) check(ctx context.Context) error {
	name, text := b.prefix+checkName+rand.Text(), "Kura checks that it can store files here.\n"
	sum := sha256.Sum256([]byte(text))
	if err := b.write(ctx, name, strings.NewReader(text), int64(len(text)), hex.EncodeToString(sum[:])); err != nil {
		return err
	}
	stop := errors.New("stop")
	listed := b.list(ctx, func(string, time.Time, int64) error { return stop })
	if errors.Is(listed, stop) {
		listed = nil
	}
	return cmp.Or(b.compare(ctx, name, text), listed, b.delete(ctx, name))
}

func (b *bucket) compare(ctx context.Context, name, text string) error {
	content, err := b.read(ctx, name)
	if err != nil {
		return err
	}
	defer content.Close()
	got, err := io.ReadAll(content)
	if err != nil {
		return b.failure("read", err)
	}
	if string(got) != text {
		return fmt.Errorf("object storage %s: the bucket %q returned something else than was written", b.endpoint, b.name)
	}
	return nil
}

var errStalled = errors.New("the transfer made no progress for a minute")

// stallConn ends uploads that make no progress.
type stallConn struct{ net.Conn }

func (c stallConn) Write(p []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(s3Stall)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

// stallTransport ends downloads that make no progress while they are read. A
// slow reader does not count.
type stallTransport struct{ next http.RoundTripper }

func (t stallTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	res, err := t.next.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	res.Body = &stallBody{res.Body, cancel}
	return res, nil
}

type stallBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *stallBody) Read(p []byte) (int, error) {
	timer := time.AfterFunc(s3Stall, b.cancel)
	n, err := b.ReadCloser.Read(p)
	if !timer.Stop() && err != nil && !errors.Is(err, io.EOF) {
		err = errStalled
	}
	return n, err
}

func (b *stallBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}
