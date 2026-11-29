// Package assetstore owns durable managed-file publication and private reads.
// SQL stores its references, not public URLs. Scanned media and playback-session
// scratch are deliberately outside this module.
package assetstore

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

var (
	ErrUnavailable = errors.New("managed asset storage is unavailable")
	ErrInvalid     = errors.New("invalid managed asset reference or configuration")
	ErrIntegrity   = errors.New("managed asset integrity check failed")
)

const MaxProviderImageBytes int64 = 64 << 20
const maxSinglePutBytes int64 = 5 << 30

type Config struct {
	Backend                          string
	Bucket, Region, Endpoint, Prefix string
	PathStyle, AllowHTTP             bool
}

var bucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var targetPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

func (cfg Config) Validate() error {
	if cfg.Backend != "" && cfg.Backend != "local" && cfg.Backend != "s3" {
		return ErrInvalid
	}
	if cfg.Bucket == "" {
		if cfg.Backend == "s3" || cfg.Endpoint != "" || cfg.Prefix != "" || cfg.PathStyle || cfg.AllowHTTP {
			return ErrInvalid
		}
		return nil
	}
	if !bucketPattern.MatchString(cfg.Bucket) || strings.TrimSpace(cfg.Region) == "" ||
		(cfg.Prefix != "" && !safeKey(cfg.Prefix)) {
		return ErrInvalid
	}
	if cfg.Endpoint != "" {
		u, err := url.Parse(cfg.Endpoint)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			(u.Path != "" && u.Path != "/") || (u.Scheme != "https" && !(cfg.AllowHTTP && u.Scheme == "http")) {
			return ErrInvalid
		}
	}
	return nil
}

type Store struct {
	root   string
	cfg    Config
	remote *s3.Client
	target string
}
type Published struct {
	Key, SHA256 string
	Size        int64
}
type File struct {
	io.ReadSeekCloser
	Size     int64
	Modified time.Time
}

func New(ctx context.Context, localRoot string, cfg Config) (*Store, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	store := &Store{root: localRoot, cfg: cfg}
	if cfg.Bucket != "" {
		configuration, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(cfg.Region), awsconfig.WithRetryMaxAttempts(3))
		if err != nil {
			return nil, ErrUnavailable
		}
		store.remote = s3.NewFromConfig(configuration, func(options *s3.Options) {
			options.UsePathStyle = cfg.PathStyle
			// Only Velvet's validated endpoint participates in storage identity.
			// Do not let unrelated SDK endpoint environment/profile settings redirect it.
			options.BaseEndpoint = nil
			if cfg.Endpoint != "" {
				options.BaseEndpoint = aws.String(strings.TrimRight(cfg.Endpoint, "/"))
			}
		})
		digest := sha256.Sum256([]byte(strings.TrimRight(cfg.Endpoint, "/") + "\x00" + cfg.Region + "\x00" + cfg.Bucket + "\x00" + cfg.Prefix))
		store.target = hex.EncodeToString(digest[:16])
	}
	return store, nil
}

func (store *Store) UsesS3() bool { return store != nil && store.cfg.Backend == "s3" }

// ProviderRoot identifies an internal object-store location, never a scan root.
func (store *Store) ProviderRoot(providerID string) string {
	if !store.UsesS3() || !safeKey(providerID) || strings.Contains(providerID, "/") {
		return ""
	}
	return "velvet-s3://" + store.target + "/providers/" + providerID
}

func IsRemoteSource(root string) bool {
	u, err := url.Parse(root)
	return err == nil && u.Scheme == "velvet-s3" && targetPattern.MatchString(u.Host) &&
		u.User == nil && u.RawQuery == "" && u.Fragment == "" &&
		strings.HasPrefix(u.Path, "/providers/") && safeKey(strings.TrimPrefix(u.Path, "/"))
}

func SourceReference(root, relative string) (string, error) {
	if !IsRemoteSource(root) || !safeKey(relative) {
		return "", ErrInvalid
	}
	u, _ := url.Parse(root)
	return "s3:" + u.Host + ":" + strings.TrimPrefix(u.Path, "/") + "/" + relative, nil
}

func safeKey(key string) bool {
	return key != "" && key != "." && len(key) <= 450 && !strings.ContainsAny(key, "\\\x00\r\n:?#%") &&
		!strings.HasPrefix(key, "/") && path.Clean(key) == key && key != ".." && !strings.HasPrefix(key, "../")
}

func (store *Store) Publish(ctx context.Context, key, stagedPath string) (Published, error) {
	if !safeKey(key) || strings.Contains(key, "/") {
		return Published{}, ErrInvalid
	}
	file, digest, size, err := hashedFile(ctx, stagedPath)
	if err != nil {
		return Published{}, err
	}
	defer file.Close()
	if store.UsesS3() {
		// Immutable generations keep reads pinned even during force-regeneration.
		objectKey := "generated/" + strings.TrimSuffix(key, path.Ext(key)) + "/" + digest + path.Ext(key)
		return store.put(ctx, objectKey, file, digest, size)
	}
	if store.root == "" {
		return Published{}, ErrUnavailable
	}
	if err := os.MkdirAll(store.root, 0750); err != nil {
		return Published{}, ErrUnavailable
	}
	partial, err := os.CreateTemp(store.root, ".finalizing-*")
	if err != nil {
		return Published{}, ErrUnavailable
	}
	defer os.Remove(partial.Name())
	_, copyErr := io.Copy(partial, &contextReader{ctx, file})
	if copyErr == nil {
		copyErr = partial.Sync()
	}
	closeErr := partial.Close()
	if copyErr != nil {
		return Published{}, copyErr
	}
	if closeErr != nil {
		return Published{}, ErrUnavailable
	}
	if err := os.Rename(partial.Name(), filepath.Join(store.root, key)); err != nil {
		return Published{}, ErrUnavailable
	}
	directory, err := os.Open(store.root)
	if err != nil {
		return Published{}, ErrUnavailable
	}
	defer directory.Close()
	if err := directory.Sync(); err != nil {
		return Published{}, ErrUnavailable
	}
	return Published{key, digest, size}, nil
}

func (store *Store) PublishProvider(ctx context.Context, providerID, relative, stagedPath string) error {
	root := store.ProviderRoot(providerID)
	ref, err := SourceReference(root, relative)
	if err != nil {
		return err
	}
	key, err := store.remoteKey(ref)
	if err != nil {
		return err
	}
	file, digest, size, err := hashedFile(ctx, stagedPath)
	if err != nil {
		return err
	}
	defer file.Close()
	if size > MaxProviderImageBytes || !strings.HasPrefix(path.Base(relative), digest+".") {
		return ErrIntegrity
	}
	_, err = store.put(ctx, key, file, digest, size)
	return err
}

func hashedFile(ctx context.Context, filename string) (*os.File, string, int64, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, "", 0, ErrUnavailable
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, "", 0, ErrInvalid
	}
	hash := sha256.New()
	size, err := io.Copy(hash, &contextReader{ctx, file})
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = file.Close()
		return nil, "", 0, err
	}
	return file, hex.EncodeToString(hash.Sum(nil)), size, nil
}

func (store *Store) put(ctx context.Context, key string, file *os.File, digest string, size int64) (Published, error) {
	if size > maxSinglePutBytes {
		return Published{}, fmt.Errorf("%w: single-object upload exceeds 5 GiB", ErrInvalid)
	}
	ref := "s3:" + store.target + ":" + key
	existing, err := store.head(ctx, key)
	if err == nil {
		if aws.ToInt64(existing.ContentLength) != size || existing.Metadata["sha256"] != digest {
			return Published{}, ErrIntegrity
		}
		return Published{ref, digest, size}, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Published{}, err
	}
	checksum, _ := hex.DecodeString(digest)
	_, err = store.remote.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(store.cfg.Bucket),
		Key: aws.String(store.objectKey(key)), Body: file, ContentLength: aws.Int64(size),
		IfNoneMatch:    aws.String("*"),
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(checksum)), Metadata: map[string]string{"sha256": digest}})
	if err != nil {
		var apiError smithy.APIError
		if !errors.As(err, &apiError) || apiError.ErrorCode() != "PreconditionFailed" {
			return Published{}, remoteError(ctx, err)
		}
		// Another worker published the same immutable key. Verify it below.
	}
	verified, err := store.head(ctx, key)
	if err != nil {
		return Published{}, err
	}
	if aws.ToInt64(verified.ContentLength) != size || verified.Metadata["sha256"] != digest {
		return Published{}, ErrIntegrity
	}
	return Published{ref, digest, size}, nil
}

func (store *Store) objectKey(key string) string {
	if store.cfg.Prefix == "" {
		return key
	}
	return store.cfg.Prefix + "/" + key
}

func (store *Store) remoteKey(ref string) (string, error) {
	parts := strings.SplitN(ref, ":", 3)
	if len(parts) != 3 || parts[0] != "s3" || !targetPattern.MatchString(parts[1]) || !safeKey(parts[2]) {
		return "", ErrInvalid
	}
	if store == nil || store.remote == nil || parts[1] != store.target {
		return "", ErrUnavailable
	}
	return parts[2], nil
}

func (store *Store) head(ctx context.Context, key string) (*s3.HeadObjectOutput, error) {
	result, err := store.remote.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(store.cfg.Bucket), Key: aws.String(store.objectKey(key))})
	if err != nil {
		classified := remoteError(ctx, err)
		if errors.Is(classified, os.ErrNotExist) {
			// HEAD has no error body: a missing bucket also looks like a 404.
			// Confirm the bucket itself is reachable before declaring bytes missing.
			if _, bucketErr := store.remote.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(store.cfg.Bucket)}); bucketErr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, ErrUnavailable
			}
		}
		return nil, classified
	}
	if result.ContentLength == nil || *result.ContentLength < 0 || result.ETag == nil ||
		!digestPattern.MatchString(result.Metadata["sha256"]) {
		return nil, ErrIntegrity
	}
	return result, nil
}

func remoteError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var apiError smithy.APIError
	if errors.As(err, &apiError) {
		switch apiError.ErrorCode() {
		case "NotFound", "NoSuchKey":
			return os.ErrNotExist
		}
	}
	// NoSuchBucket, AccessDenied and transport failures are not missing artwork.
	return ErrUnavailable
}

func (store *Store) Open(ctx context.Context, ref string) (*File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.HasPrefix(ref, "s3:") {
		key, err := store.remoteKey(ref)
		if err != nil {
			return nil, err
		}
		info, err := store.head(ctx, key)
		if err != nil {
			return nil, err
		}
		reader := &remoteReader{ctx: ctx, store: store, key: key, etag: aws.ToString(info.ETag), size: *info.ContentLength}
		return &File{ReadSeekCloser: reader, Size: reader.size, Modified: aws.ToTime(info.LastModified)}, nil
	}
	if !safeKey(ref) {
		return nil, ErrInvalid
	}
	root, err := os.OpenRoot(store.root)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer root.Close()
	file, err := root.Open(filepath.FromSlash(ref))
	if err != nil {
		return nil, localError(err)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, ErrUnavailable
	}
	return &File{ReadSeekCloser: file, Size: info.Size(), Modified: info.ModTime()}, nil
}

// Remove deletes the managed file ref names, as Open reads it; a file that
// is already gone is not an error. A generated asset's file is removed only
// once its row is deleted, so nothing reads it afterwards.
func (store *Store) Remove(ctx context.Context, ref string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.HasPrefix(ref, "s3:") {
		key, err := store.remoteKey(ref)
		if err != nil {
			return err
		}
		if _, err := store.remote.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(store.cfg.Bucket),
			Key: aws.String(store.objectKey(key))}); err != nil {
			if classified := remoteError(ctx, err); !errors.Is(classified, os.ErrNotExist) {
				return classified
			}
		}
		return nil
	}
	if !safeKey(ref) {
		return ErrInvalid
	}
	root, err := os.OpenRoot(store.root)
	if err != nil {
		return ErrUnavailable
	}
	defer root.Close()
	if err := root.Remove(filepath.FromSlash(ref)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ErrUnavailable
	}
	return nil
}

func localError(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return os.ErrNotExist
	}
	return ErrUnavailable
}

// Materialize downloads only bounded provider images, never arbitrary videos.
// The caller owns cleanup; no permanent local mirror or unbounded cache is kept.
func (store *Store) Materialize(ctx context.Context, root, relative, runtimeRoot string) (string, func(), error) {
	ref, err := SourceReference(root, relative)
	if err != nil {
		return "", func() {}, err
	}
	file, err := store.Open(ctx, ref)
	if err != nil {
		return "", func() {}, err
	}
	defer file.Close()
	if file.Size < 1 || file.Size > MaxProviderImageBytes {
		return "", func() {}, ErrIntegrity
	}
	if err := os.MkdirAll(runtimeRoot, 0750); err != nil {
		return "", func() {}, ErrUnavailable
	}
	temp, err := os.CreateTemp(runtimeRoot, "managed-image-*")
	if err != nil {
		return "", func() {}, ErrUnavailable
	}
	cleanup := func() { _ = temp.Close(); _ = os.Remove(temp.Name()) }
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(temp, hash), io.LimitReader(file, MaxProviderImageBytes+1))
	closeErr := temp.Close()
	digest := hex.EncodeToString(hash.Sum(nil))
	if copyErr != nil || closeErr != nil || written != file.Size || !strings.HasPrefix(path.Base(relative), digest+".") {
		cleanup()
		if ctx.Err() != nil {
			return "", func() {}, ctx.Err()
		}
		return "", func() {}, ErrIntegrity
	}
	return temp.Name(), cleanup, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

// remoteReader pins all range requests to the HEAD ETag. It holds at most one
// streaming response body and never buffers the object or writes a delivery cache.
type remoteReader struct {
	ctx          context.Context
	store        *Store
	key, etag    string
	size, offset int64
	body         io.ReadCloser
	closed       bool
}

func (r *remoteReader) Read(buffer []byte) (int, error) {
	if r.closed {
		return 0, os.ErrClosed
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if len(buffer) == 0 {
		return 0, nil
	}
	if r.offset >= r.size {
		return 0, io.EOF
	}
	if r.body == nil {
		result, err := r.store.remote.GetObject(r.ctx, &s3.GetObjectInput{Bucket: aws.String(r.store.cfg.Bucket),
			Key: aws.String(r.store.objectKey(r.key)), IfMatch: aws.String(r.etag), Range: aws.String(fmt.Sprintf("bytes=%d-", r.offset))})
		if err != nil {
			return 0, remoteError(r.ctx, err)
		}
		if aws.ToString(result.ETag) != r.etag || aws.ToInt64(result.ContentLength) != r.size-r.offset {
			_ = result.Body.Close()
			return 0, ErrIntegrity
		}
		r.body = result.Body
	}
	n, err := r.body.Read(buffer)
	r.offset += int64(n)
	if errors.Is(err, io.EOF) && r.offset < r.size {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (r *remoteReader) Seek(offset int64, whence int) (int64, error) {
	if r.closed {
		return 0, os.ErrClosed
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.offset
	case io.SeekEnd:
		offset += r.size
	default:
		return 0, ErrInvalid
	}
	if offset < 0 {
		return 0, ErrInvalid
	}
	if offset != r.offset && r.body != nil {
		_ = r.body.Close()
		r.body = nil
	}
	r.offset = offset
	return offset, nil
}

func (r *remoteReader) Close() error {
	r.closed = true
	if r.body != nil {
		return r.body.Close()
	}
	return nil
}
