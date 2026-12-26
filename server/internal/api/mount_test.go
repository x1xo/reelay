package api_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/reelay/server/internal/api"
	"github.com/reelay/server/internal/storage"
)

func (e *testEnv) addMountViaAPI(t *testing.T, token, label, path string) api.StorageMountView {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatalf("create mount path: %v", err)
	}
	rr := e.doJSON(http.MethodPost, "/api/v1/admin/mounts", token, map[string]any{
		"label": label,
		"path":  path,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("add mount failed: %d %s", rr.Code, rr.Body.String())
	}
	var view api.StorageMountView
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode mount: %v", err)
	}
	return view
}

func (e *testEnv) waitMountJob(t *testing.T, token, jobID string) api.MountJobView {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		rr := e.doJSON(http.MethodGet, "/api/v1/admin/mounts/jobs/"+jobID, token, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("get mount job failed: %d %s", rr.Code, rr.Body.String())
		}
		var job api.MountJobView
		if err := json.Unmarshal(rr.Body.Bytes(), &job); err != nil {
			t.Fatalf("decode mount job: %v", err)
		}
		if job.State != "running" {
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("mount job %s did not finish", jobID)
	return api.MountJobView{}
}

func TestStorageMountLifecycleTransferAndRemove(t *testing.T) {
	env := newTestEnv(t)
	adminID := env.createUser(t, "Owner", "owner-mounts@example.test", "admin", "VeryStrongPass!1", true)
	admin := env.login(t, "owner-mounts@example.test", "VeryStrongPass!1")

	secondPath := filepath.Join(env.tmpDir, "mount2")
	second := env.addMountViaAPI(t, admin.AccessToken, "USB 2", secondPath)
	if !second.Online || !second.Enabled {
		t.Fatalf("unexpected second mount state: %+v", second)
	}

	// A normal directory and the filesystem root must be rejected; duplicate paths too.
	if rr := env.doJSON(http.MethodPost, "/api/v1/admin/mounts", admin.AccessToken, map[string]any{
		"label": "Bad root", "path": string(os.PathSeparator),
	}); rr.Code != http.StatusBadRequest {
		t.Fatalf("expected root mount rejection, got %d %s", rr.Code, rr.Body.String())
	}
	if rr := env.doJSON(http.MethodPost, "/api/v1/admin/mounts", admin.AccessToken, map[string]any{
		"label": "Duplicate", "path": second.Path,
	}); rr.Code != http.StatusConflict {
		t.Fatalf("expected duplicate mount rejection, got %d %s", rr.Code, rr.Body.String())
	}

	mediaID, origAbs, thumbAbs := env.insertTestMedia(t, adminID, "move-me.jpg", 8, 8)
	origInfo, err := os.Stat(origAbs)
	if err != nil {
		t.Fatalf("stat original: %v", err)
	}
	rr := env.doJSON(http.MethodGet, "/api/v1/admin/mounts", admin.AccessToken, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list mounts failed: %d %s", rr.Code, rr.Body.String())
	}
	var listBefore struct {
		Mounts []api.StorageMountView `json:"mounts"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &listBefore); err != nil {
		t.Fatalf("decode mounts: %v", err)
	}
	var defaultBefore *api.StorageMountView
	for i := range listBefore.Mounts {
		if listBefore.Mounts[i].ID == env.mountID {
			defaultBefore = &listBefore.Mounts[i]
		}
	}
	if defaultBefore == nil || !defaultBefore.Online || defaultBefore.MediaCount != 1 || defaultBefore.UsedBytes != origInfo.Size() {
		t.Fatalf("unexpected mount stats before transfer: %+v", defaultBefore)
	}

	rr = env.doJSON(http.MethodPost, "/api/v1/admin/mounts/"+env.mountID+"/transfer", admin.AccessToken, nil)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("start transfer failed: %d %s", rr.Code, rr.Body.String())
	}
	var started api.MountJobView
	if err := json.Unmarshal(rr.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode started job: %v", err)
	}
	job := env.waitMountJob(t, admin.AccessToken, started.ID)
	if job.State != "completed" {
		t.Fatalf("transfer job failed: %+v", job)
	}

	var movedMount string
	if err := env.database.SQL.QueryRow("SELECT mount_id FROM media_items WHERE id = ?", mediaID).Scan(&movedMount); err != nil {
		t.Fatalf("read moved mount: %v", err)
	}
	if movedMount != second.ID {
		t.Fatalf("media stayed on %s, want %s", movedMount, second.ID)
	}
	rr = env.doJSON(http.MethodGet, "/api/v1/admin/mounts", admin.AccessToken, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list mounts after transfer failed: %d %s", rr.Code, rr.Body.String())
	}
	var listAfter struct {
		Mounts []api.StorageMountView `json:"mounts"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &listAfter); err != nil {
		t.Fatalf("decode mounts after transfer: %v", err)
	}
	for _, mount := range listAfter.Mounts {
		switch mount.ID {
		case env.mountID:
			if mount.MediaCount != 0 || mount.UsedBytes != 0 {
				t.Fatalf("source mount still has media stats: %+v", mount)
			}
		case second.ID:
			if mount.MediaCount != 1 || mount.UsedBytes != origInfo.Size() {
				t.Fatalf("destination mount has wrong stats: %+v", mount)
			}
		}
	}

	destStore, err := storage.Open(storage.MountDataRoot(second.Path))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	origRel, _ := filepath.Rel(env.store.Originals, origAbs)
	thumbRel, _ := filepath.Rel(env.store.Thumbs, thumbAbs)
	destOrig, err := destStore.ResolveStoredFile(destStore.Originals, filepath.ToSlash(origRel))
	if err != nil {
		t.Fatalf("resolve destination original: %v", err)
	}
	destThumb, err := destStore.ResolveStoredFile(destStore.Thumbs, filepath.ToSlash(thumbRel))
	if err != nil {
		t.Fatalf("resolve destination thumbnail: %v", err)
	}
	if _, err := os.Stat(destOrig); err != nil {
		t.Fatalf("destination original missing: %v", err)
	}
	if _, err := os.Stat(destThumb); err != nil {
		t.Fatalf("destination thumbnail missing: %v", err)
	}
	if _, err := os.Stat(origAbs); !os.IsNotExist(err) {
		t.Fatalf("source original was not removed: %v", err)
	}

	rr = env.doJSON(http.MethodPost, "/api/v1/admin/mounts/"+env.mountID+"/remove", admin.AccessToken, nil)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("start remove failed: %d %s", rr.Code, rr.Body.String())
	}
	var removeStarted api.MountJobView
	if err := json.Unmarshal(rr.Body.Bytes(), &removeStarted); err != nil {
		t.Fatalf("decode remove job: %v", err)
	}
	removeJob := env.waitMountJob(t, admin.AccessToken, removeStarted.ID)
	if removeJob.State != "completed" {
		t.Fatalf("remove job failed: %+v", removeJob)
	}
	var remaining int
	if err := env.database.SQL.QueryRow("SELECT COUNT(1) FROM storage_mounts WHERE id = ?", env.mountID).Scan(&remaining); err != nil {
		t.Fatalf("check removed mount: %v", err)
	}
	if remaining != 0 {
		t.Fatal("removed mount still exists")
	}
}

func TestUploadUsesOnlyEnabledMounts(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "Owner", "owner-upload@example.test", "admin", "VeryStrongPass!1", true)
	admin := env.login(t, "owner-upload@example.test", "VeryStrongPass!1")
	second := env.addMountViaAPI(t, admin.AccessToken, "USB 2", filepath.Join(env.tmpDir, "upload-mount2"))

	rr := env.doJSON(http.MethodPatch, "/api/v1/admin/mounts/"+env.mountID, admin.AccessToken, map[string]any{"enabled": false})
	if rr.Code != http.StatusOK {
		t.Fatalf("disable default mount failed: %d %s", rr.Code, rr.Body.String())
	}
	media := env.uploadMedia(t, admin.AccessToken, "upload-on-second.jpg", "Camera", makeTestJPEG(t, 10, 10))

	var mountID string
	if err := env.database.SQL.QueryRow("SELECT mount_id FROM media_items WHERE id = ?", media.ID).Scan(&mountID); err != nil {
		t.Fatalf("read upload mount: %v", err)
	}
	if mountID != second.ID {
		t.Fatalf("upload landed on %s, want %s", mountID, second.ID)
	}

	rr = env.doJSON(http.MethodPatch, "/api/v1/admin/mounts/"+second.ID, admin.AccessToken, map[string]any{"enabled": false})
	if rr.Code != http.StatusOK {
		t.Fatalf("disable second mount failed: %d %s", rr.Code, rr.Body.String())
	}
	data := makeTestJPEG(t, 9, 9)
	rr = env.doJSON(http.MethodPost, "/api/v1/uploads", admin.AccessToken, map[string]any{
		"expected_size":     len(data),
		"expected_sha256":   shaHex(data),
		"chunk_size":        1048576,
		"original_filename": "no-mount.jpg",
		"mime_type":         "image/jpeg",
		"metadata":          map[string]any{"bucket_display_name": "Camera"},
	})
	if rr.Code != http.StatusInsufficientStorage {
		t.Fatalf("expected 507 with no enabled mount, got %d %s", rr.Code, rr.Body.String())
	}
}

func TestMountRemoveTransfersFilesAutomatically(t *testing.T) {
	env := newTestEnv(t)
	adminID := env.createUser(t, "Owner", "owner-remove@example.test", "admin", "VeryStrongPass!1", true)
	admin := env.login(t, "owner-remove@example.test", "VeryStrongPass!1")
	second := env.addMountViaAPI(t, admin.AccessToken, "USB 2", filepath.Join(env.tmpDir, "remove-mount2"))

	mediaID, origAbs, thumbAbs := env.insertTestMedia(t, adminID, "remove-me.jpg", 8, 8)
	rr := env.doJSON(http.MethodPost, "/api/v1/admin/mounts/"+env.mountID+"/remove", admin.AccessToken, nil)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("start remove failed: %d %s", rr.Code, rr.Body.String())
	}
	var started api.MountJobView
	if err := json.Unmarshal(rr.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode remove job: %v", err)
	}
	job := env.waitMountJob(t, admin.AccessToken, started.ID)
	if job.State != "completed" || job.Kind != "remove" {
		t.Fatalf("remove job failed: %+v", job)
	}

	var movedMount string
	if err := env.database.SQL.QueryRow("SELECT mount_id FROM media_items WHERE id = ?", mediaID).Scan(&movedMount); err != nil {
		t.Fatalf("read moved mount: %v", err)
	}
	if movedMount != second.ID {
		t.Fatalf("remove did not transfer media to %s, got %s", second.ID, movedMount)
	}
	destStore, err := storage.Open(storage.MountDataRoot(second.Path))
	if err != nil {
		t.Fatalf("open destination store: %v", err)
	}
	origRel, _ := filepath.Rel(env.store.Originals, origAbs)
	thumbRel, _ := filepath.Rel(env.store.Thumbs, thumbAbs)
	destOrig, _ := destStore.ResolveStoredFile(destStore.Originals, filepath.ToSlash(origRel))
	destThumb, _ := destStore.ResolveStoredFile(destStore.Thumbs, filepath.ToSlash(thumbRel))
	if _, err := os.Stat(destOrig); err != nil {
		t.Fatalf("destination original missing: %v", err)
	}
	if _, err := os.Stat(destThumb); err != nil {
		t.Fatalf("destination thumbnail missing: %v", err)
	}

	var remaining int
	if err := env.database.SQL.QueryRow("SELECT COUNT(1) FROM storage_mounts WHERE id = ?", env.mountID).Scan(&remaining); err != nil {
		t.Fatalf("check removed mount: %v", err)
	}
	if remaining != 0 {
		t.Fatal("removed mount still exists")
	}
}

func TestTransferFailsSafelyWithoutDestination(t *testing.T) {
	env := newTestEnv(t)
	adminID := env.createUser(t, "Owner", "owner-no-dest@example.test", "admin", "VeryStrongPass!1", true)
	admin := env.login(t, "owner-no-dest@example.test", "VeryStrongPass!1")
	mediaID, origAbs, _ := env.insertTestMedia(t, adminID, "stay-put.jpg", 8, 8)

	rr := env.doJSON(http.MethodPost, "/api/v1/admin/mounts/"+env.mountID+"/transfer", admin.AccessToken, nil)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("start transfer failed: %d %s", rr.Code, rr.Body.String())
	}
	var started api.MountJobView
	if err := json.Unmarshal(rr.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode transfer job: %v", err)
	}
	job := env.waitMountJob(t, admin.AccessToken, started.ID)
	if job.State != "failed" {
		t.Fatalf("expected failed transfer, got %+v", job)
	}
	var mountID string
	if err := env.database.SQL.QueryRow("SELECT mount_id FROM media_items WHERE id = ?", mediaID).Scan(&mountID); err != nil {
		t.Fatalf("read media mount: %v", err)
	}
	if mountID != env.mountID {
		t.Fatalf("media moved without destination: %s", mountID)
	}
	if _, err := os.Stat(origAbs); err != nil {
		t.Fatalf("source media disappeared after failed transfer: %v", err)
	}
}
