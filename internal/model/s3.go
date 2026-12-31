package model

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kdsmith18542/GoEdgeInfer/internal/config"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// DownloadModelFromS3 downloads a model file from S3/MinIO to a local path
func DownloadModelFromS3(ctx context.Context, endpoint, bucket, accessKey, secretKey, region string, useSSL bool, objectKey, destPath string) error {
	if strings.TrimSpace(destPath) == "" || strings.Contains(destPath, "..") || strings.ContainsRune(destPath, 0) {
		return errors.New("invalid destination path")
	}
	destPath = filepath.Clean(destPath)
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: useSSL,
		Region: region,
	})
	if err != nil {
		return err
	}
	obj, err := client.GetObject(ctx, bucket, objectKey, minio.GetObjectOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = obj.Close() }()
	f, err := os.Create(destPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(f, obj)
	return err
}

// ListRemoteModelsS3 lists all model objects in the configured S3/MinIO bucket/prefix
func ListRemoteModelsS3(ctx context.Context, cfg *config.Config) ([]string, error) {
	client, err := minio.New(cfg.S3.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.S3.AccessKey, cfg.S3.SecretKey, ""),
		Secure: cfg.S3.UseSSL,
		Region: cfg.S3.Region,
	})
	if err != nil {
		return nil, err
	}
	bucket := cfg.S3.Bucket
	prefix := ""
	var models []string
	for obj := range client.ListObjects(ctx, bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if obj.Err != nil {
			return nil, obj.Err
		}
		models = append(models, obj.Key)
	}
	return models, nil
}

// CleanupLocalModelCache removes model files in the given absolute directory
// that are not present in keepPaths.
func CleanupLocalModelCache(cacheDir string, keepPaths map[string]struct{}) error {
	if !filepath.IsAbs(cacheDir) {
		return errors.New("cache directory must be an absolute path")
	}
	// Normalize from the filesystem root so ".." components cannot escape the
	// intended directory layout before reading and deleting entries.
	cacheDir = filepath.Clean("/" + cacheDir)
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !filepath.IsLocal(name) {
			continue
		}
		fullPath := filepath.Join(cacheDir, name)
		if _, keep := keepPaths[fullPath]; !keep {
			_ = os.Remove(fullPath)
		}
	}
	return nil
}

// DeleteModelFromS3 deletes a model object from S3/MinIO
func DeleteModelFromS3(ctx context.Context, cfg *config.Config, objectKey string) error {
	client, err := minio.New(cfg.S3.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.S3.AccessKey, cfg.S3.SecretKey, ""),
		Secure: cfg.S3.UseSSL,
		Region: cfg.S3.Region,
	})
	if err != nil {
		return err
	}
	return client.RemoveObject(ctx, cfg.S3.Bucket, objectKey, minio.RemoveObjectOptions{})
}

// UploadModelToS3 uploads a local file to S3/MinIO
func UploadModelToS3(ctx context.Context, cfg *config.Config, localPath, objectKey string) error {
	if strings.TrimSpace(localPath) == "" || strings.Contains(localPath, "..") || strings.ContainsRune(localPath, 0) {
		return errors.New("invalid local path")
	}
	localPath = filepath.Clean(localPath)
	client, err := minio.New(cfg.S3.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.S3.AccessKey, cfg.S3.SecretKey, ""),
		Secure: cfg.S3.UseSSL,
		Region: cfg.S3.Region,
	})
	if err != nil {
		return err
	}
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	stat, err := f.Stat()
	if err != nil {
		return err
	}
	_, err = client.PutObject(ctx, cfg.S3.Bucket, objectKey, f, stat.Size(), minio.PutObjectOptions{})
	return err
}
