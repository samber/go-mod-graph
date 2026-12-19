package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const (
	// A KB-sized object answers in well under a second; 60s covers B2 cold paths and SDK retries.
	defaultS3OpTimeout = 60 * time.Second
	// SDK default (3) is too low for a multi-minute job against a flaky link; 5 matches the proxy client.
	defaultS3Attempts = 5
	// Largest object the crawler reads back (sitemaps are the biggest, a few MB).
	maxS3ObjectBytes = 64 << 20
	redactedBucket   = "<bucket>"
	redactedSecret   = "<redacted>"
)

// b2RegionRE extracts the region from a Backblaze B2 S3 endpoint host (s3.<region>.backblazeb2.com).
var b2RegionRE = regexp.MustCompile(`^s3\.([a-z0-9-]+)\.backblazeb2\.com$`)

// S3Config configures an S3-compatible bucket.
type S3Config struct {
	Endpoint string // host or URL; https assumed when no scheme
	Region   string // optional: derived from a B2 endpoint host
	KeyID    string
	AppKey   string
	Bucket   string

	// Test hooks; zero values select production defaults.
	HTTPClient aws.HTTPClient
	OpTimeout  time.Duration
	Attempts   int
}

// S3Store is a Store on one S3-compatible bucket (Backblaze B2).
type S3Store struct {
	client  *s3.Client
	bucket  string
	timeout time.Duration
	secrets []string // redacted from every error message
}

// s3Error carries a message with secrets and bucket names removed; the
// original error stays reachable through Unwrap for errors.Is/As.
type s3Error struct {
	msg string
	err error
}

func (e *s3Error) Error() string { return e.msg }
func (e *s3Error) Unwrap() error { return e.err }

// NewS3Store builds a store. It performs no network call.
func NewS3Store(cfg S3Config) (*S3Store, error) {
	if cfg.Endpoint == "" || cfg.KeyID == "" || cfg.AppKey == "" || cfg.Bucket == "" {
		return nil, fmt.Errorf("%w: s3 endpoint, key id, app key and bucket are all required", errUsage)
	}
	endpoint := cfg.Endpoint
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	region := cfg.Region
	if region == "" {
		host := strings.TrimPrefix(strings.TrimPrefix(endpoint, "https://"), "http://")
		host, _, _ = strings.Cut(host, "/")
		host, _, _ = strings.Cut(host, ":")
		if m := b2RegionRE.FindStringSubmatch(host); m != nil {
			region = m[1]
		}
	}
	if region == "" {
		return nil, fmt.Errorf("%w: cannot derive the S3 region from the endpoint, set B2_S3_REGION", errUsage)
	}
	attempts := cfg.Attempts
	if attempts <= 0 {
		attempts = defaultS3Attempts
	}
	timeout := cfg.OpTimeout
	if timeout <= 0 {
		timeout = defaultS3OpTimeout
	}
	opts := s3.Options{
		Region:       region,
		BaseEndpoint: aws.String(endpoint),
		Credentials:  credentials.NewStaticCredentialsProvider(cfg.KeyID, cfg.AppKey, ""),
		UsePathStyle: true,
		// B2 predates the CRC trailer checksums newer SDKs add by default: only compute them when an operation requires it.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		RetryMaxAttempts:           attempts,
		HTTPClient:                 cfg.HTTPClient,
	}
	if opts.HTTPClient == nil {
		// Never decode transparently: Content-Encoding gzip objects are stored and compared as stored.
		opts.HTTPClient = &http.Client{Transport: &http.Transport{DisableCompression: true, Proxy: http.ProxyFromEnvironment}}
	}
	return &S3Store{
		client:  s3.New(opts),
		bucket:  cfg.Bucket,
		timeout: timeout,
		secrets: []string{cfg.AppKey, cfg.KeyID},
	}, nil
}

func (s *S3Store) wrap(op, key string, err error) error {
	msg := err.Error()
	for _, sec := range s.secrets {
		msg = strings.ReplaceAll(msg, sec, redactedSecret)
	}
	msg = strings.ReplaceAll(msg, s.bucket, redactedBucket)
	return &s3Error{msg: fmt.Sprintf("s3 %s %s: %s", op, key, msg), err: err}
}

func isS3NotFound(err error) bool {
	var re *awshttp.ResponseError
	return errors.As(err, &re) && re.HTTPStatusCode() == http.StatusNotFound
}

// Head implements Store.
func (s *S3Store) Head(ctx context.Context, key string) (ObjectInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		if isS3NotFound(err) {
			return ObjectInfo{}, fmt.Errorf("%s: %w", key, ErrNotExist)
		}
		return ObjectInfo{}, s.wrap("head", key, err)
	}
	info := ObjectInfo{Size: aws.ToInt64(out.ContentLength), Metadata: map[string]string{}}
	for k, v := range out.Metadata {
		info.Metadata[strings.ToLower(k)] = v
	}
	return info, nil
}

// Get implements Store.
func (s *S3Store) Get(ctx context.Context, key string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		if isS3NotFound(err) {
			return nil, fmt.Errorf("%s: %w", key, ErrNotExist)
		}
		return nil, s.wrap("get", key, err)
	}
	defer func() { _ = out.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(out.Body, maxS3ObjectBytes+1))
	if err != nil {
		return nil, s.wrap("get", key, err)
	}
	if len(data) > maxS3ObjectBytes {
		return nil, s.wrap("get", key, fmt.Errorf("%w: object exceeds %d bytes", ErrMalformed, maxS3ObjectBytes))
	}
	if out.ContentLength != nil && int64(len(data)) != *out.ContentLength {
		return nil, s.wrap("get", key, fmt.Errorf("%w: short body: %d of %d bytes", ErrMalformed, len(data), *out.ContentLength))
	}
	return data, nil
}

// List implements Store with ListObjectsV2, following continuation tokens.
func (s *S3Store) List(ctx context.Context, prefix string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	var keys []string
	pager := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{Bucket: aws.String(s.bucket), Prefix: aws.String(prefix)})
	for pager.HasMorePages() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, s.wrap("list", prefix, err)
		}
		for _, o := range page.Contents {
			keys = append(keys, aws.ToString(o.Key))
		}
	}
	sort.Strings(keys)
	return keys, nil
}

// Put implements Store. S3 PUT is atomic: readers see the old or the new object.
func (s *S3Store) Put(ctx context.Context, key string, body []byte, opts PutOptions) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	in := &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(body),
		ContentLength: aws.Int64(int64(len(body))),
		Metadata:      opts.Metadata,
	}
	if opts.ContentType != "" {
		in.ContentType = aws.String(opts.ContentType)
	}
	if opts.ContentEncoding != "" {
		in.ContentEncoding = aws.String(opts.ContentEncoding)
	}
	if _, err := s.client.PutObject(ctx, in); err != nil {
		return s.wrap("put", key, err)
	}
	return nil
}
