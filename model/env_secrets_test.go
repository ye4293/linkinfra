package model

import (
	"os"
	"testing"

	"github.com/songquanpeng/one-api/common/config"
)

func TestUpdateOptionMap_EnvOverridesDBForFileStorage(t *testing.T) {
	oldKey, oldSecret, oldEndpoint := config.CfFileAccessKey, config.CfFileSecretKey, config.CfFileEndpoint
	oldMap := config.OptionMap
	config.OptionMapRWMutex.Lock()
	config.OptionMap = map[string]string{}
	config.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		config.OptionMapRWMutex.Lock()
		config.OptionMap = oldMap
		config.OptionMapRWMutex.Unlock()
	})
	t.Cleanup(func() {
		config.CfFileAccessKey, config.CfFileSecretKey, config.CfFileEndpoint = oldKey, oldSecret, oldEndpoint
	})
	t.Setenv("CF_FILE_ACCESS_KEY", "env-key")
	t.Setenv("CF_FILE_SECRET_KEY", "env-secret")
	t.Setenv("CF_FILE_ENDPOINT", "https://env.example")

	if err := updateOptionMap("CfFileAccessKey", "db-key"); err != nil {
		t.Fatal(err)
	}
	if err := updateOptionMap("CfFileSecretKey", "db-secret"); err != nil {
		t.Fatal(err)
	}
	if err := updateOptionMap("CfFileEndpoint", "https://db.example"); err != nil {
		t.Fatal(err)
	}
	if config.CfFileAccessKey != "env-key" || config.CfFileSecretKey != "env-secret" || config.CfFileEndpoint != "https://env.example" {
		t.Fatalf("env should win over db: %q %q %q", config.CfFileAccessKey, config.CfFileSecretKey, config.CfFileEndpoint)
	}
}

func TestUpdateOptionMap_FallsBackToDBWhenEnvUnset(t *testing.T) {
	old := config.CfFileAccessKey
	oldMap := config.OptionMap
	config.OptionMapRWMutex.Lock()
	config.OptionMap = map[string]string{}
	config.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		config.CfFileAccessKey = old
		config.OptionMapRWMutex.Lock()
		config.OptionMap = oldMap
		config.OptionMapRWMutex.Unlock()
	})
	t.Setenv("CF_FILE_ACCESS_KEY", "")
	os.Unsetenv("CF_FILE_ACCESS_KEY")
	if err := updateOptionMap("CfFileAccessKey", "db-key"); err != nil {
		t.Fatal(err)
	}
	if config.CfFileAccessKey != "db-key" {
		t.Fatalf("expected db fallback, got %q", config.CfFileAccessKey)
	}
}
