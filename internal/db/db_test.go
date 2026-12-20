package db

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"noder/internal/config"
	"noder/internal/model"
)

func TestInitDB(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "noder-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	config.Init(tmpDir)

	db, err := InitDB()
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	ctx := context.Background()

	// 检查种子入口机端点（endpoints 表）
	var endpoints []*model.Endpoint
	if err := db.NewSelect().Model(&endpoints).Scan(ctx); err != nil {
		t.Fatalf("Failed to query endpoints: %v", err)
	}
	if len(endpoints) != 3 {
		t.Errorf("Expected 3 seed endpoints, got %d", len(endpoints))
	}

	// 检查种子用户及通过 AccessGrant 解析出的动态节点
	var users []*model.User
	if err := db.NewSelect().Model(&users).Scan(ctx); err != nil {
		t.Fatalf("Failed to query users: %v", err)
	}
	if len(users) != 1 {
		t.Errorf("Expected 1 seed user, got %d", len(users))
	}
	resolved, err := GetActiveResolvedNodes(ctx, users[0].ID)
	if err != nil {
		t.Fatalf("GetActiveResolvedNodes failed: %v", err)
	}
	if len(resolved) != 3 {
		t.Errorf("Expected user to have 3 active resolved nodes, got %d", len(resolved))
	}

	// 检查 DB 文件是否存在
	if _, err := os.Stat(filepath.Join(tmpDir, "data.db")); err != nil {
		t.Errorf("data.db file not created: %v", err)
	}
}
