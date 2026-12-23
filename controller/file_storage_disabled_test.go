package controller

import (
	"context"
	"errors"
	"testing"

	commonConfig "github.com/songquanpeng/one-api/common/config"
)

func TestUploadsRefuseWhenFileStorageUnconfigured(t *testing.T) {
	old := []string{commonConfig.CfFileAccessKey, commonConfig.CfFileSecretKey, commonConfig.CfFileEndpoint, commonConfig.CfBucketFileName}
	t.Cleanup(func() {
		commonConfig.CfFileAccessKey, commonConfig.CfFileSecretKey = old[0], old[1]
		commonConfig.CfFileEndpoint, commonConfig.CfBucketFileName = old[2], old[3]
	})
	commonConfig.CfFileAccessKey, commonConfig.CfFileSecretKey, commonConfig.CfFileEndpoint, commonConfig.CfBucketFileName = "", "", "", ""

	if _, err := UploadFileR2WithUrl(context.Background(), nil, "a.png", "image/png"); !errors.Is(err, errFileStorageDisabled) {
		t.Fatalf("UploadFileR2WithUrl should fail fast without config, got %v", err)
	}
	if _, err := UploadVideoBase64ToR2("AAAA", 1, "mp4"); !errors.Is(err, errFileStorageDisabled) {
		t.Fatalf("UploadVideoBase64ToR2 should fail fast without config, got %v", err)
	}
	if err := DeleteFileR2(context.Background(), "x.png"); err != nil {
		t.Fatalf("DeleteFileR2 should be a no-op without config, got %v", err)
	}
}
