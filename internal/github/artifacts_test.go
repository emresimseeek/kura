package github

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func makeTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestDownloadArtifactZipRedirectAndSecurity(t *testing.T) {
	ctx := t.Context()
	payload := makeTestZip(t, map[string][]byte{
		"internal/store/testdata/2.5.7.sqlite.jsonl.gz": {0x1f, 0x8b, 0x08, 0x00, 0xde, 0xad, 0xbe, 0xef},
	})
	sum := sha256.Sum256(payload)
	wantDigest := "sha256:" + hex.EncodeToString(sum[:])
	secretToken := "invented-gh-bearer"
	secretQuery := "sig=invented-sas-value"

	t.Run("follows allowed Azure blob redirect without forwarding token or GitHub headers", func(t *testing.T) {
		blobHost := "productionresultssa12.blob.core.windows.net"
		blobURL := "https://" + blobHost + "/actions-results/abc/artifact.zip?" + secretQuery
		var sawAPIAuth, sawBlobCall bool
		api := API{
			HTTP: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					switch r.URL.Host {
					case "api.github.com":
						if r.Header.Get("Authorization") != "Bearer "+secretToken {
							t.Errorf("missing token on GitHub API call")
						}
						sawAPIAuth = true
						h := make(http.Header)
						h.Set("Location", blobURL)
						return &http.Response{
							StatusCode: http.StatusFound,
							Status:     "302 Found",
							Header:     h,
							Body:       http.NoBody,
							Request:    r,
						}, nil
					case blobHost:
						sawBlobCall = true
						if r.Header.Get("Authorization") != "" {
							t.Errorf("token leaked to storage host")
						}
						if r.Header.Get("Accept") != "" {
							t.Errorf("Accept leaked to storage host")
						}
						if r.Header.Get("X-GitHub-Api-Version") != "" {
							t.Errorf("X-GitHub-Api-Version leaked to storage host")
						}
						return &http.Response{
							StatusCode:    http.StatusOK,
							Status:        "200 OK",
							ContentLength: int64(len(payload)),
							Header:        http.Header{"Content-Type": {"application/zip"}},
							Body:          io.NopCloser(bytes.NewReader(payload)),
							Request:       r,
						}, nil
					default:
						t.Fatalf("unexpected host: %s", r.URL.Host)
						return nil, nil
					}
				}),
			},
		}
		var out bytes.Buffer
		n, gotDigest, err := api.Token(secretToken).DownloadArtifactZip(ctx, "acme/app", 7, 1<<20, wantDigest, &out)
		if err != nil {
			t.Fatalf("DownloadArtifactZip: %v", err)
		}
		if !sawAPIAuth || !sawBlobCall {
			t.Fatalf("expected both API and blob calls: api=%v blob=%v", sawAPIAuth, sawBlobCall)
		}
		if n != int64(len(payload)) || gotDigest != wantDigest || !bytes.Equal(out.Bytes(), payload) {
			t.Fatalf("unexpected output: n=%d digest=%s bytes_equal=%v", n, gotDigest, bytes.Equal(out.Bytes(), payload))
		}
	})

	t.Run("refuses disallowed redirect host, plain http, and second redirect without leaking url or token", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			location string
		}{
			{"evil host", "https://evil.example/steal?" + secretQuery},
			{"plain http", "http://productionresultssa0.blob.core.windows.net/a?" + secretQuery},
			{"userinfo", "https://user@productionresultssa0.blob.core.windows.net/a?" + secretQuery},
		} {
			t.Run(tc.name, func(t *testing.T) {
				api := API{
					HTTP: &http.Client{
						Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
							h := make(http.Header)
							h.Set("Location", tc.location)
							return &http.Response{StatusCode: http.StatusFound, Header: h, Body: http.NoBody, Request: r}, nil
						}),
					},
				}
				var out bytes.Buffer
				_, _, err := api.Token(secretToken).DownloadArtifactZip(ctx, "acme/app", 7, 1<<20, wantDigest, &out)
				if KindOf(err) != Refused {
					t.Fatalf("expected Refused, got %v", err)
				}
				msg := err.Error()
				for _, forbidden := range []string{secretToken, secretQuery, "evil.example", "productionresultssa0"} {
					if strings.Contains(msg, forbidden) {
						t.Fatalf("error leaked %q: %s", forbidden, msg)
					}
				}
			})
		}

		// Second redirect from the storage host must fail without leaking either URL.
		api := API{
			HTTP: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					h := make(http.Header)
					if r.URL.Host == "api.github.com" {
						h.Set("Location", "https://productionresultssa0.blob.core.windows.net/first?"+secretQuery)
					} else {
						h.Set("Location", "https://productionresultssa1.blob.core.windows.net/second?"+secretQuery)
					}
					return &http.Response{StatusCode: http.StatusFound, Header: h, Body: http.NoBody, Request: r}, nil
				}),
			},
		}
		var out bytes.Buffer
		_, _, err := api.Token(secretToken).DownloadArtifactZip(ctx, "acme/app", 7, 1<<20, wantDigest, &out)
		if KindOf(err) != Refused {
			t.Fatalf("expected Refused on second redirect, got %v", err)
		}
		if strings.Contains(err.Error(), secretQuery) || strings.Contains(err.Error(), "blob.core.windows.net") {
			t.Fatalf("second redirect leaked target: %v", err)
		}
	})

	t.Run("scrubs transport errors on storage redirect", func(t *testing.T) {
		api := API{
			HTTP: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.URL.Host == "api.github.com" {
						h := make(http.Header)
						h.Set("Location", "https://productionresultssa0.blob.core.windows.net/file?"+secretQuery)
						return &http.Response{StatusCode: http.StatusFound, Header: h, Body: http.NoBody, Request: r}, nil
					}
					return nil, errors.New("dial failed for https://productionresultssa0.blob.core.windows.net/file?" + secretQuery + " token=" + secretToken)
				}),
			},
		}
		var out bytes.Buffer
		_, _, err := api.Token(secretToken).DownloadArtifactZip(ctx, "acme/app", 7, 1<<20, wantDigest, &out)
		if KindOf(err) != Down {
			t.Fatalf("expected Down, got %v", err)
		}
		if strings.Contains(err.Error(), secretQuery) || strings.Contains(err.Error(), secretToken) || strings.Contains(err.Error(), "blob.core.windows.net") {
			t.Fatalf("transport error leaked redirect or token: %v", err)
		}
	})

	t.Run("enforces 410 gone, size cap, digest mismatch, and empty digest fallback", func(t *testing.T) {
		serve := func(status int, body []byte) *Client {
			return API{
				HTTP: &http.Client{
					Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						return &http.Response{
							StatusCode: status,
							Status:     http.StatusText(status),
							Header:     http.Header{},
							Body:       io.NopCloser(bytes.NewReader(body)),
							Request:    r,
						}, nil
					}),
				},
			}.Token(secretToken)
		}
		var out bytes.Buffer
		_, _, err := serve(http.StatusGone, nil).DownloadArtifactZip(ctx, "acme/app", 7, 1<<20, "", &out)
		if ge, ok := errors.AsType[*Error](err); !ok || ge.Kind != Gone || ge.Status != http.StatusGone {
			t.Fatalf("expected 410 Gone, got %v", err)
		}

		out.Reset()
		_, _, err = serve(http.StatusOK, payload).DownloadArtifactZip(ctx, "acme/app", 7, int64(len(payload)-1), "", &out)
		if ge, ok := errors.AsType[*Error](err); !ok || ge.Status != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 size limit error, got %v", err)
		}

		out.Reset()
		badDigest := "sha256:" + strings.Repeat("0", 64)
		_, _, err = serve(http.StatusOK, payload).DownloadArtifactZip(ctx, "acme/app", 7, 1<<20, badDigest, &out)
		if KindOf(err) != Refused {
			t.Fatalf("expected Refused on digest mismatch, got %v", err)
		}

		out.Reset()
		_, _, err = serve(http.StatusOK, payload).DownloadArtifactZip(ctx, "acme/app", 7, 1<<20, "md5:0123456789abcdef0123456789abcdef", &out)
		if KindOf(err) != Refused {
			t.Fatalf("expected Refused on unsupported digest, got %v", err)
		}

		out.Reset()
		n, gotDigest, err := serve(http.StatusOK, payload).DownloadArtifactZip(ctx, "acme/app", 7, 1<<20, "", &out)
		if err != nil || n != int64(len(payload)) || gotDigest != wantDigest {
			t.Fatalf("expected success without expected digest: n=%d digest=%s err=%v", n, gotDigest, err)
		}
	})
}
