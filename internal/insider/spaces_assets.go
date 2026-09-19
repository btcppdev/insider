package insider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type SpacesAssetConfig struct {
	Endpoint  string
	Region    string
	Bucket    string
	Key       string
	Secret    string
	PublicURL string
}

type SpacesAssetStorage struct {
	bucket    string
	publicURL string
	presigner *s3.PresignClient
	now       func() time.Time
}

func NewSpacesAssetStorage(config SpacesAssetConfig) (*SpacesAssetStorage, error) {
	if strings.TrimSpace(config.Endpoint) == "" || strings.TrimSpace(config.Region) == "" || strings.TrimSpace(config.Bucket) == "" || strings.TrimSpace(config.Key) == "" || strings.TrimSpace(config.Secret) == "" {
		return nil, errors.New("Spaces asset storage requires endpoint, region, bucket, key, and secret")
	}
	endpoint, err := url.Parse(config.Endpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" {
		return nil, errors.New("Spaces endpoint must be an HTTPS URL")
	}
	publicURL := strings.TrimRight(strings.TrimSpace(config.PublicURL), "/")
	if publicURL == "" {
		publicURL = endpoint.Scheme + "://" + config.Bucket + "." + endpoint.Host
	}
	client := s3.NewFromConfig(aws.Config{
		Region:      config.Region,
		Credentials: credentials.NewStaticCredentialsProvider(config.Key, config.Secret, ""),
		HTTPClient:  &http.Client{Timeout: 30 * time.Second},
	}, func(options *s3.Options) {
		options.BaseEndpoint = aws.String(endpoint.String())
		options.UsePathStyle = false
	})
	return &SpacesAssetStorage{bucket: config.Bucket, publicURL: publicURL, presigner: s3.NewPresignClient(client), now: time.Now}, nil
}

func (storage *SpacesAssetStorage) Prepare(ctx context.Context, request AssetRequest) (*PreparedAsset, error) {
	key := assetObjectKey(request.Name, storage.now())
	input := &s3.PutObjectInput{
		Bucket:        aws.String(storage.bucket),
		Key:           aws.String(key),
		ContentType:   aws.String(request.ContentType),
		ContentLength: aws.Int64(request.Size),
		CacheControl:  aws.String("public, max-age=31536000, immutable"),
		ACL:           s3types.ObjectCannedACLPublicRead,
	}
	prepared, err := storage.presigner.PresignPutObject(ctx, input, func(options *s3.PresignOptions) {
		options.Expires = 15 * time.Minute
	})
	if err != nil {
		return nil, fmt.Errorf("sign Spaces upload: %w", err)
	}
	headers := make(map[string]string, len(prepared.SignedHeader))
	for name, values := range prepared.SignedHeader {
		if strings.EqualFold(name, "host") || strings.EqualFold(name, "content-length") {
			continue
		}
		headers[name] = strings.Join(values, ",")
	}
	return &PreparedAsset{
		UploadURL:  prepared.URL,
		PublicURL:  storage.publicURL + "/" + key,
		Method:     prepared.Method,
		Headers:    headers,
		Kind:       request.Kind,
		Name:       request.Name,
		Direct:     true,
		ObjectKey:  key,
		ValidUntil: storage.now().Add(15 * time.Minute),
	}, nil
}
