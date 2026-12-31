package services

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

type stallBlobs struct {
	head []byte
	fail error
}

func (s stallBlobs) List(ctx context.Context, _ string) ([]blobObject, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s stallBlobs) Open(ctx context.Context, _ string) (io.ReadCloser, error) {
	return io.NopCloser(io.MultiReader(bytes.NewReader(s.head), stallReader{ctx, s.fail})), nil
}

type stallReader struct {
	ctx  context.Context
	fail error
}

func (r stallReader) Read([]byte) (int, error) {
	if r.fail != nil {
		return 0, r.fail
	}
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

func TestObjectStoreTimeoutsAreTransient(t *testing.T) {
	ctx := context.Background()
	line := []byte(`{"nodeId":"n1"}` + "\n")
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(line)
	w.Flush()
	enc, _ := zstd.NewWriter(nil)
	zs := enc.EncodeAll(line, nil)

	b := timedBlobs{stallBlobs{}, 20 * time.Millisecond}
	if _, err := b.List(ctx, "p"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("List err = %v", err)
	}
	poller := NewPoller(nil, nil, DefaultPollerConfig())
	for key, head := range map[string][]byte{"a.ndjson": line, "a.ndjson.gz": gz.Bytes(), "b.ndjson.gz": nil, "a.ndjson.zst": zs[:len(zs)-2]} {
		for _, fail := range []error{nil, io.ErrUnexpectedEOF} {
			blobs := timedBlobs{stallBlobs{head, fail}, 20 * time.Millisecond}
			src := &ObjectStoreSource{blobs: blobs}
			_, _, err := src.readFlowLogs(ctx, poller, key)
			if err == nil || permanentReadError(err) {
				t.Errorf("%s (%v): err = %v, want a transient error", key, fail, err)
			}
			_, _, err = (&AuditPoller{blobs: blobs}).readObject(ctx, key)
			if err == nil || permanentReadError(err) {
				t.Errorf("audit %s (%v): err = %v, want a transient error", key, fail, err)
			}
		}
	}
	// A body that ended early on the server side is still corrupt.
	src := &ObjectStoreSource{blobs: timedBlobs{stallBlobs{gz.Bytes(), io.EOF}, time.Second}}
	if _, _, err := src.readFlowLogs(ctx, poller, "a.ndjson.gz"); !permanentReadError(err) {
		t.Errorf("truncated gzip err = %v, want permanent", err)
	}
}

func TestDownloadCutMidLineIsTransient(t *testing.T) {
	ctx := context.Background()
	line := []byte(`{"nodeId":"n1","logged":"2026-01-01T00:00:00Z"}` + "\n")
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(line)
	w.Write(line[:20])
	w.Flush()
	poller := NewPoller(nil, nil, DefaultPollerConfig())
	for key, head := range map[string][]byte{"a.ndjson": append(append([]byte{}, line...), line[:20]...), "a.ndjson.gz": gz.Bytes()} {
		src := &ObjectStoreSource{blobs: timedBlobs{stallBlobs{head, io.ErrUnexpectedEOF}, time.Second}}
		if _, _, err := src.readFlowLogs(ctx, poller, key); err == nil || permanentReadError(err) {
			t.Errorf("%s: err = %v, want a transient error", key, err)
		}
	}
}
