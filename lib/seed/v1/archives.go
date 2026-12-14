package seed

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const maxArchive = 256 << 20

// Archives reads a release archive of Comparanda's results by its key. An
// error wraps ErrUnknownKey for a key it does not hold, or ErrUnavailable.
type Archives interface {
	Get(ctx context.Context, key string) ([]byte, error)
}

// S3Archives reads archives from one private bucket, with the credentials
// the SDK's default chain finds: Pod Identity's in the cluster.
type S3Archives struct {
	bucket string
	client *s3.Client
}

func NewS3Archives(ctx context.Context, bucket, region string) (*S3Archives, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return nil, fmt.Errorf("results bucket: %w", err)
	}
	return &S3Archives{bucket: bucket, client: s3.NewFromConfig(cfg)}, nil
}

func (a *S3Archives) Get(ctx context.Context, key string) ([]byte, error) {
	out, err := a.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(a.bucket), Key: aws.String(key)})
	var missing *types.NoSuchKey
	if errors.As(err, &missing) {
		return nil, fmt.Errorf("%w: the results bucket holds no %q", ErrUnknownKey, key)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: read %q: %w", ErrUnavailable, key, err)
	}
	defer out.Body.Close()
	if n := aws.ToInt64(out.ContentLength); n > maxArchive {
		return nil, fmt.Errorf("%w: %q is over %d bytes", ErrInvalid, key, maxArchive)
	}
	buf := bytes.NewBuffer(make([]byte, 0, aws.ToInt64(out.ContentLength)))
	_, err = buf.ReadFrom(io.LimitReader(out.Body, maxArchive+1))
	b := buf.Bytes()
	if err != nil {
		return nil, fmt.Errorf("%w: read %q: %w", ErrUnavailable, key, err)
	}
	if len(b) > maxArchive {
		return nil, fmt.Errorf("%w: %q is over %d bytes", ErrInvalid, key, maxArchive)
	}
	return b, nil
}

// archiveCache holds the last archive read, so a load's activities read it
// once. A key names one release, which is never overwritten, so a held key is
// never re-read. Safe for concurrent use.
type archiveCache struct {
	archives Archives // nil where the worker has no results bucket
	mu       sync.Mutex
	key      string
	zr       *zip.Reader
}

func (c *archiveCache) open(ctx context.Context, key string) (*zip.Reader, error) {
	if c.archives == nil {
		return nil, fmt.Errorf("%w: this worker has no results bucket", ErrInvalid)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key == key && c.zr != nil {
		return c.zr, nil
	}
	c.key, c.zr = "", nil // let the old archive go before the next is read
	b, err := c.archives.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, fmt.Errorf("%w: %q is not a zip: %v", ErrInvalid, key, err)
	}
	c.key, c.zr = key, zr
	return zr, nil
}
