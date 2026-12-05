package storage

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
)

// These tests talk to a real MinIO and are skipped unless
// SR_MINIO_TEST_ENDPOINT (host:port) is set, e.g.
//
//	docker run -d --name sr-minio-test -p 19000:9000 \
//	  -e MINIO_ROOT_USER=admin -e MINIO_ROOT_PASSWORD=password123 \
//	  minio/minio server /data
//	SR_MINIO_TEST_ENDPOINT=localhost:19000 go test ./storage -run Integration
//
// Credentials default to admin / password123 (SR_MINIO_TEST_ACCESS_KEY,
// SR_MINIO_TEST_SECRET_KEY). They write to the session-recorder bucket under
// a random recorder ID - do not point them at a production MinIO.
func integrationMinio(t *testing.T) *Minio {
	t.Helper()
	endpoint := os.Getenv("SR_MINIO_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SR_MINIO_TEST_ENDPOINT not set")
	}
	access := os.Getenv("SR_MINIO_TEST_ACCESS_KEY")
	if access == "" {
		access = "admin"
	}
	secret := os.Getenv("SR_MINIO_TEST_SECRET_KEY")
	if secret == "" {
		secret = "password123"
	}
	m, err := NewMinioStorage(endpoint, "", "", access, secret)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := m.waitForBucket(ctx); err != nil {
		t.Fatal(err)
	}
	return m
}

// The final chunk of a session is uploaded unpadded and still composes:
// data.raw holds exactly the audio that came in, no trailing zeros.
func TestIntegrationShortLastChunkComposes(t *testing.T) {
	m := integrationMinio(t)
	ctx := context.Background()
	recorderID, sessionID := uuid.New(), uuid.New()

	full := bytes.Repeat([]byte{1, 2}, minChunkSize/2+512) // just over 5 MiB
	tail := bytes.Repeat([]byte{3, 4}, 4096)               // 8 KiB

	chunk := &minioChunk{sessionID: sessionID, buffer: bytes.NewBuffer(nil)}
	if _, err := m.client.PutObject(ctx, bucketName, recorderID.String()+"/sessions/"+sessionID.String()+"/chunks/0000000000000000",
		bytes.NewReader(full), int64(len(full)), minio.PutObjectOptions{}); err != nil {
		t.Fatal(err)
	}
	chunk.number = 1
	chunk.buffer = bytes.NewBuffer(append([]byte(nil), tail...))

	if err := m.flushChunks(ctx, recorderID, sessionID, chunk); err != nil {
		t.Fatalf("flushChunks: %v", err)
	}
	if err := m.composeChunksIntoRaw(ctx, recorderID, sessionID); err != nil {
		t.Fatalf("composeChunksIntoRaw with a short last part: %v", err)
	}

	obj, err := m.client.GetObject(ctx, bucketName, recorderID.String()+"/sessions/"+sessionID.String()+"/data.raw", minio.GetObjectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(obj)
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte(nil), full...), tail...)
	if len(got) != len(want) {
		t.Fatalf("data.raw is %d bytes, want %d (padding left in?)", len(got), len(want))
	}
	if !bytes.Equal(got, want) {
		t.Fatal("data.raw content differs from the chunks sent")
	}

	for o := range m.client.ListObjects(ctx, bucketName, minio.ListObjectsOptions{Prefix: recorderID.String() + "/", Recursive: true}) {
		_ = m.client.RemoveObject(ctx, bucketName, o.Key, minio.RemoveObjectOptions{})
	}
}

// waitForBucket keeps trying until MinIO is up, and gives up with the context.
func TestIntegrationWaitForBucketGivesUpWithContext(t *testing.T) {
	if os.Getenv("SR_MINIO_TEST_ENDPOINT") == "" {
		t.Skip("SR_MINIO_TEST_ENDPOINT not set")
	}
	m, err := NewMinioStorage("127.0.0.1:1", "", "", "x", "y") // nothing listens there
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := m.waitForBucket(ctx); err == nil {
		t.Fatal("waitForBucket succeeded without a MinIO")
	}
	if elapsed := time.Since(start); elapsed < 2*time.Second {
		t.Fatalf("gave up after %v, before the context ended", elapsed)
	}
}
