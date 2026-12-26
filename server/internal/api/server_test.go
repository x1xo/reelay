package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/reelay/server/internal/api"
	"github.com/reelay/server/internal/auth"
	"github.com/reelay/server/internal/config"
	"github.com/reelay/server/internal/db"
	"github.com/reelay/server/internal/scrypto"
	"github.com/reelay/server/internal/storage"
	"github.com/reelay/server/internal/thumbs"
)

type testEnv struct {
	srv      *api.Server
	handler  http.Handler
	database *db.DB
	store    *storage.Store
	mountID  string
	authSvc  *auth.Service
	cfg      config.Config
	tmpDir   string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.DBPath = filepath.Join(tmp, "test.db")
	// Tests do not have a real USB mount; allow a temp directory as a mount.
	cfg.AllowNonMountStorage = true
	cfg.PublicBaseURL = "https://gallery.example.test"
	// Lower Argon2id parameters strictly inside unit tests for speed while staying valid.
	cfg.ArgonMemoryKiB = 16 * 1024
	cfg.ArgonTime = 1
	cfg.ArgonThreads = 1
	cfg.MaxChunkSize = 2 * 1024 * 1024
	cfg.DefaultChunkSize = 1 * 1024 * 1024
	if err := cfg.Validate(); err != nil {
		t.Fatalf("cfg.Validate: %v", err)
	}

	database, err := db.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	mountDir := filepath.Join(tmp, "mount1")
	if err := os.MkdirAll(mountDir, 0o700); err != nil {
		t.Fatalf("create mount dir: %v", err)
	}
	canonicalMount, store, err := storage.CreateMountStore(mountDir, true)
	if err != nil {
		t.Fatalf("storage.CreateMountStore: %v", err)
	}
	mountID := scrypto.NewUUID()
	now := db.NowUTC()
	if _, err := database.SQL.Exec(`
INSERT INTO storage_mounts (id, label, path, enabled, created_at, updated_at)
VALUES (?, 'Test mount', ?, 1, ?, ?)`, mountID, canonicalMount, now, now); err != nil {
		t.Fatalf("insert test mount: %v", err)
	}
	authSvc := auth.NewService(database, cfg)
	thumbGen := thumbs.New(database, 1, 256)
	thumbGen.Start()
	t.Cleanup(thumbGen.Stop)

	srv := api.NewServer(cfg, database, authSvc, thumbGen)
	return &testEnv{
		srv:      srv,
		handler:  srv.Handler(),
		database: database,
		store:    store,
		mountID:  mountID,
		authSvc:  authSvc,
		cfg:      cfg,
		tmpDir:   tmp,
	}
}

func (e *testEnv) createUser(t *testing.T, displayName, email, role, password string, pwEnabled bool) string {
	t.Helper()
	id := scrypto.NewUUID()
	var pwHash any
	if password != "" {
		h, err := scrypto.HashPassword(password, e.authSvc.ArgonParams())
		if err != nil {
			t.Fatalf("HashPassword: %v", err)
		}
		pwHash = h
	}
	var emailArg any
	if email != "" {
		emailArg = email
	}
	pwe := 0
	if pwEnabled {
		pwe = 1
	}
	now := db.NowUTC()
	if _, err := e.database.SQL.Exec(`
INSERT INTO users (id, email, display_name, role, password_hash, password_login_enabled, status, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, 'active', ?, ?)`, id, emailArg, displayName, role, pwHash, pwe, now, now); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return id
}

func (e *testEnv) doJSON(method, path, bearer string, body any) *httptest.ResponseRecorder {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.RemoteAddr = "127.0.0.1:45678"
	rr := httptest.NewRecorder()
	e.handler.ServeHTTP(rr, req)
	return rr
}

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	// Append harmless trailing comment-like marker bytes after EOI to prove zero re-encoding / bit-exactness.
	buf.Write([]byte("REELAY_EXACT_BYTES_SENTINEL_1234567890"))
	return buf.Bytes()
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func (e *testEnv) login(t *testing.T, email, password string) auth.TokenPair {
	t.Helper()
	rr := e.doJSON(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"email": email, "password": password,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("login failed for %s: %d %s", email, rr.Code, rr.Body.String())
	}
	var pair auth.TokenPair
	if err := json.Unmarshal(rr.Body.Bytes(), &pair); err != nil {
		t.Fatalf("unmarshal login pair: %v", err)
	}
	if pair.AccessToken == "" {
		t.Fatalf("login for %s returned no access token", email)
	}
	return pair
}

// insertTestMedia inserts an owned media row and its original/thumbnail files directly.
func (e *testEnv) insertTestMedia(t *testing.T, userID, filename string, width, height int) (id, origAbs, thumbAbs string) {
	t.Helper()
	id = scrypto.NewUUID()
	data := makeTestJPEG(t, width, height)
	origRel, origPath, err := e.store.OriginalRelAndAbs(userID, id, filename, "image/jpeg")
	if err != nil {
		t.Fatalf("OriginalRelAndAbs: %v", err)
	}
	if err := os.WriteFile(origPath, data, 0o600); err != nil {
		t.Fatalf("write original: %v", err)
	}
	thumbRel, thumbPath, err := e.store.ThumbRelAndAbs(userID, id)
	if err != nil {
		t.Fatalf("ThumbRelAndAbs: %v", err)
	}
	if err := os.WriteFile(thumbPath, []byte("thumbnail"), 0o600); err != nil {
		t.Fatalf("write thumbnail: %v", err)
	}
	if _, err := e.database.SQL.Exec(`
INSERT INTO media_items (id, user_id, original_filename, mime_type, size_bytes, sha256, mount_id, storage_path, thumb_path, created_at)
VALUES (?, ?, ?, 'image/jpeg', ?, ?, ?, ?, ?, ?)`,
		id, userID, filename, len(data), shaHex(data), e.mountID, origRel, thumbRel, db.NowUTC(),
	); err != nil {
		t.Fatalf("insert media: %v", err)
	}
	return id, origPath, thumbPath
}

func (e *testEnv) mediaTrashedAt(t *testing.T, token, mediaID string) *string {
	t.Helper()
	rr := e.doJSON(http.MethodGet, "/api/v1/media/"+mediaID, token, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get media %s failed: %d %s", mediaID, rr.Code, rr.Body.String())
	}
	var item struct {
		TrashedAt *string `json:"trashed_at"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &item); err != nil {
		t.Fatalf("unmarshal media %s: %v", mediaID, err)
	}
	return item.TrashedAt
}

func (e *testEnv) uploadMedia(t *testing.T, token, filename, bucket string, data []byte) api.MediaItem {
	t.Helper()
	rr := e.doJSON(http.MethodPost, "/api/v1/uploads", token, map[string]any{
		"expected_size":     len(data),
		"expected_sha256":   shaHex(data),
		"original_filename": filename,
		"mime_type":         "image/jpeg",
		"metadata": map[string]any{
			"bucket_display_name": bucket,
			"relative_path":       "DCIM/" + bucket + "/",
		},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create upload failed: %d %s", rr.Code, rr.Body.String())
	}
	var created struct {
		UploadID string `json:"upload_id"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal upload session: %v", err)
	}

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/uploads/"+created.UploadID, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Upload-Offset", "0")
	req.Header.Set("Content-Type", "application/offset+octet-stream")
	req.RemoteAddr = "127.0.0.1:45678"
	rrPatch := httptest.NewRecorder()
	e.handler.ServeHTTP(rrPatch, req)
	if rrPatch.Code != http.StatusNoContent {
		t.Fatalf("upload chunk failed: %d %s", rrPatch.Code, rrPatch.Body.String())
	}

	rrDone := e.doJSON(http.MethodPost, "/api/v1/uploads/"+created.UploadID+"/complete", token, nil)
	if rrDone.Code != http.StatusCreated {
		t.Fatalf("complete upload failed: %d %s", rrDone.Code, rrDone.Body.String())
	}
	var media api.MediaItem
	if err := json.Unmarshal(rrDone.Body.Bytes(), &media); err != nil {
		t.Fatalf("unmarshal completed media: %v", err)
	}
	return media
}

func (e *testEnv) createAlbum(t *testing.T, token, name string, mediaIDs []string) api.Album {
	t.Helper()
	rr := e.doJSON(http.MethodPost, "/api/v1/albums", token, map[string]any{"name": name})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create album failed: %d %s", rr.Code, rr.Body.String())
	}
	var album api.Album
	if err := json.Unmarshal(rr.Body.Bytes(), &album); err != nil {
		t.Fatalf("unmarshal album: %v", err)
	}
	if len(mediaIDs) > 0 {
		rr = e.doJSON(http.MethodPost, "/api/v1/albums/"+album.ID+"/items", token, map[string]any{
			"media_ids": mediaIDs,
		})
		if rr.Code != http.StatusOK {
			t.Fatalf("add album items failed: %d %s", rr.Code, rr.Body.String())
		}
	}
	return album
}

func (e *testEnv) listAlbums(t *testing.T, token string) []api.Album {
	t.Helper()
	rr := e.doJSON(http.MethodGet, "/api/v1/albums", token, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list albums failed: %d %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Albums []api.Album `json:"albums"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal albums: %v", err)
	}
	return resp.Albums
}

func TestAlbumDeleteMovesMediaToTrashAndBulk(t *testing.T) {
	env := newTestEnv(t)
	aliceID := env.createUser(t, "Alice", "alice-albums@example.test", "user", "AliceAlbumsPass1!", true)
	_ = env.createUser(t, "Bob", "bob-albums@example.test", "user", "BobAlbumsPass1!!", true)
	alice := env.login(t, "alice-albums@example.test", "AliceAlbumsPass1!")
	bob := env.login(t, "bob-albums@example.test", "BobAlbumsPass1!!")

	m1, m1Orig, _ := env.insertTestMedia(t, aliceID, "one.jpg", 10, 10)
	m2, _, _ := env.insertTestMedia(t, aliceID, "two.jpg", 11, 10)
	m3, _, _ := env.insertTestMedia(t, aliceID, "three.jpg", 12, 10)
	m4, _, _ := env.insertTestMedia(t, aliceID, "four.jpg", 13, 10)

	trip := env.createAlbum(t, alice.AccessToken, "Trip", []string{m1, m2})

	// Bob cannot delete Alice's album through either route.
	if rr := env.doJSON(http.MethodDelete, "/api/v1/albums/"+trip.ID, bob.AccessToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("IDOR failure: Bob deleted Alice's album (%d)", rr.Code)
	}
	rr := env.doJSON(http.MethodPost, "/api/v1/albums/delete/bulk", bob.AccessToken, map[string]any{
		"ids": []string{trip.ID},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("Bob bulk album delete failed: %d", rr.Code)
	}
	if env.mediaTrashedAt(t, alice.AccessToken, m1) != nil {
		t.Fatal("IDOR failure: Bob's album deletion trashed Alice's media")
	}

	// Alice deletes one album: the grouping disappears and its media goes to Trash.
	rr = env.doJSON(http.MethodDelete, "/api/v1/albums/"+trip.ID, alice.AccessToken, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("album delete failed: %d %s", rr.Code, rr.Body.String())
	}
	var deleteResp struct {
		DeletedCount      int `json:"deleted_count"`
		MediaTrashedCount int `json:"media_trashed_count"`
		SkippedCount      int `json:"skipped_count"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &deleteResp); err != nil {
		t.Fatalf("unmarshal album delete response: %v", err)
	}
	if deleteResp.DeletedCount != 1 || deleteResp.MediaTrashedCount != 2 || deleteResp.SkippedCount != 0 {
		t.Fatalf("unexpected album delete response: %+v", deleteResp)
	}
	if env.mediaTrashedAt(t, alice.AccessToken, m1) == nil || env.mediaTrashedAt(t, alice.AccessToken, m2) == nil {
		t.Fatal("album media was not moved to Trash")
	}
	if _, err := os.Stat(m1Orig); err != nil {
		t.Fatal("album deletion removed the original media file")
	}
	for _, album := range env.listAlbums(t, alice.AccessToken) {
		if album.ID == trip.ID {
			t.Fatal("deleted album still appears in the list")
		}
	}
	if rr := env.doJSON(http.MethodDelete, "/api/v1/albums/"+trip.ID, alice.AccessToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting an already-deleted album, got %d", rr.Code)
	}

	// Bulk delete two albums plus an unknown ID.
	third := env.createAlbum(t, alice.AccessToken, "Three", []string{m3})
	fourth := env.createAlbum(t, alice.AccessToken, "Four", []string{m4})
	unknown := scrypto.NewUUID()
	rr = env.doJSON(http.MethodPost, "/api/v1/albums/delete/bulk", alice.AccessToken, map[string]any{
		"ids": []string{third.ID, fourth.ID, unknown},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("bulk album delete failed: %d %s", rr.Code, rr.Body.String())
	}
	var bulkResp struct {
		DeletedCount      int `json:"deleted_count"`
		MediaTrashedCount int `json:"media_trashed_count"`
		SkippedCount      int `json:"skipped_count"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &bulkResp); err != nil {
		t.Fatalf("unmarshal bulk album delete response: %v", err)
	}
	if bulkResp.DeletedCount != 2 || bulkResp.MediaTrashedCount != 2 || bulkResp.SkippedCount != 1 {
		t.Fatalf("unexpected bulk album delete response: %+v", bulkResp)
	}
	if env.mediaTrashedAt(t, alice.AccessToken, m3) == nil || env.mediaTrashedAt(t, alice.AccessToken, m4) == nil {
		t.Fatal("bulk album deletion did not trash media")
	}

	tooMany := make([]string, 201)
	for i := range tooMany {
		tooMany[i] = scrypto.NewUUID()
	}
	for _, body := range []any{
		map[string]any{},
		map[string]any{"ids": []string{"not-a-uuid"}},
		map[string]any{"ids": tooMany},
	} {
		if rr := env.doJSON(http.MethodPost, "/api/v1/albums/delete/bulk", alice.AccessToken, body); rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid bulk album delete, got %d %s", rr.Code, rr.Body.String())
		}
	}

	// Restoring a photo from Trash must not recreate the deleted album.
	if rr := env.doJSON(http.MethodPost, "/api/v1/media/"+m1+"/restore", alice.AccessToken, nil); rr.Code != http.StatusOK {
		t.Fatalf("restore media failed: %d", rr.Code)
	}
	if env.mediaTrashedAt(t, alice.AccessToken, m1) != nil {
		t.Fatal("restored media is still trashed")
	}
	for _, album := range env.listAlbums(t, alice.AccessToken) {
		if album.Name == "Trip" {
			t.Fatal("restoring media recreated the deleted album")
		}
	}
}

func TestDeletingSyncedAlbumStopsAutoRecreation(t *testing.T) {
	env := newTestEnv(t)
	aliceID := env.createUser(t, "Alice", "alice-sync@example.test", "user", "AliceSyncPass1!", true)
	alice := env.login(t, "alice-sync@example.test", "AliceSyncPass1!")

	first := env.uploadMedia(t, alice.AccessToken, "camera-one.jpg", "Camera", makeTestJPEG(t, 20, 20))
	var camera api.Album
	found := false
	for _, album := range env.listAlbums(t, alice.AccessToken) {
		if album.Kind == "synced" && album.Name == "Camera" {
			camera = album
			found = true
		}
	}
	if !found {
		t.Fatal("expected the upload to create a synced Camera album")
	}

	rr := env.doJSON(http.MethodDelete, "/api/v1/albums/"+camera.ID, alice.AccessToken, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete synced album failed: %d %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		DeletedCount          int `json:"deleted_count"`
		MediaTrashedCount     int `json:"media_trashed_count"`
		SyncedSuppressedCount int `json:"synced_suppressed_count"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal synced album delete response: %v", err)
	}
	if resp.DeletedCount != 1 || resp.MediaTrashedCount != 1 || resp.SyncedSuppressedCount != 1 {
		t.Fatalf("unexpected synced album delete response: %+v", resp)
	}
	if env.mediaTrashedAt(t, alice.AccessToken, first.ID) == nil {
		t.Fatal("deleting a synced album did not move its media to Trash")
	}

	second := env.uploadMedia(t, alice.AccessToken, "camera-two.jpg", "Camera", makeTestJPEG(t, 21, 20))
	for _, album := range env.listAlbums(t, alice.AccessToken) {
		if album.Kind == "synced" && album.Name == "Camera" {
			t.Fatal("deleted synced album was recreated by a later upload")
		}
	}
	if env.mediaTrashedAt(t, alice.AccessToken, second.ID) != nil {
		t.Fatal("new upload after album deletion was unexpectedly trashed")
	}

	var suppressed int
	if err := env.database.SQL.QueryRow(
		"SELECT COUNT(1) FROM album_sync_suppressions WHERE user_id = ? AND source_key = ?",
		aliceID, "camera",
	).Scan(&suppressed); err != nil {
		t.Fatalf("check album sync suppression: %v", err)
	}
	if suppressed != 1 {
		t.Fatalf("expected one sync suppression row, got %d", suppressed)
	}
}

func TestBulkMediaTrashRestoreDelete(t *testing.T) {
	env := newTestEnv(t)
	aliceID := env.createUser(t, "Alice", "alice-bulk@example.test", "user", "AliceBulkPass1!", true)
	_ = env.createUser(t, "Bob", "bob-bulk@example.test", "user", "BobBulkPass1!!", true)
	alice := env.login(t, "alice-bulk@example.test", "AliceBulkPass1!")
	bob := env.login(t, "bob-bulk@example.test", "BobBulkPass1!!")

	m1, m1Orig, m1Thumb := env.insertTestMedia(t, aliceID, "one.jpg", 10, 10)
	m2, m2Orig, m2Thumb := env.insertTestMedia(t, aliceID, "two.jpg", 11, 10)
	m3, m3Orig, _ := env.insertTestMedia(t, aliceID, "three.jpg", 12, 10)

	tooMany := make([]string, 201)
	for i := range tooMany {
		tooMany[i] = scrypto.NewUUID()
	}
	for _, body := range []any{
		map[string]any{},
		map[string]any{"ids": []string{}},
		map[string]any{"ids": []string{"not-a-uuid"}},
		map[string]any{"ids": tooMany},
	} {
		if rr := env.doJSON(http.MethodPost, "/api/v1/media/trash/bulk", alice.AccessToken, body); rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid bulk trash request, got %d %s", rr.Code, rr.Body.String())
		}
	}

	// Bob's bulk trash of Alice's IDs must not affect her media.
	rr := env.doJSON(http.MethodPost, "/api/v1/media/trash/bulk", bob.AccessToken, map[string]any{
		"ids": []string{m1, m2},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("Bob bulk trash failed: %d %s", rr.Code, rr.Body.String())
	}
	if at := env.mediaTrashedAt(t, alice.AccessToken, m1); at != nil {
		t.Fatal("IDOR failure: Bob trashed Alice's media via bulk endpoint")
	}

	// Alice bulk-trashes two items and includes one unknown ID.
	rr = env.doJSON(http.MethodPost, "/api/v1/media/trash/bulk", alice.AccessToken, map[string]any{
		"ids": []string{m1, m2, scrypto.NewUUID()},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("bulk trash failed: %d %s", rr.Code, rr.Body.String())
	}
	var trashedResp struct {
		TrashedCount   int `json:"trashed_count"`
		RequestedCount int `json:"requested_count"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &trashedResp)
	if trashedResp.TrashedCount != 2 || trashedResp.RequestedCount != 3 {
		t.Fatalf("unexpected bulk trash response: %+v", trashedResp)
	}
	if env.mediaTrashedAt(t, alice.AccessToken, m1) == nil || env.mediaTrashedAt(t, alice.AccessToken, m2) == nil {
		t.Fatal("bulk trash did not mark both items trashed")
	}
	if env.mediaTrashedAt(t, alice.AccessToken, m3) != nil {
		t.Fatal("bulk trash trashed an unselected item")
	}

	// Bob cannot restore Alice's trashed items; Alice can.
	rr = env.doJSON(http.MethodPost, "/api/v1/media/restore/bulk", bob.AccessToken, map[string]any{
		"ids": []string{m1, m2},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("Bob bulk restore failed: %d", rr.Code)
	}
	if env.mediaTrashedAt(t, alice.AccessToken, m1) == nil {
		t.Fatal("IDOR failure: Bob restored Alice's media via bulk endpoint")
	}
	rr = env.doJSON(http.MethodPost, "/api/v1/media/restore/bulk", alice.AccessToken, map[string]any{
		"ids": []string{m1, m2},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("bulk restore failed: %d %s", rr.Code, rr.Body.String())
	}
	var restoredResp struct {
		RestoredCount int `json:"restored_count"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &restoredResp)
	if restoredResp.RestoredCount != 2 {
		t.Fatalf("unexpected bulk restore response: %+v", restoredResp)
	}
	if env.mediaTrashedAt(t, alice.AccessToken, m1) != nil || env.mediaTrashedAt(t, alice.AccessToken, m2) != nil {
		t.Fatal("bulk restore did not clear trashed_at")
	}

	// A bulk permanent delete must ignore items that are not in Trash.
	rr = env.doJSON(http.MethodPost, "/api/v1/media/delete/bulk", alice.AccessToken, map[string]any{
		"ids": []string{m3},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("bulk delete non-trashed failed: %d %s", rr.Code, rr.Body.String())
	}
	var deleteResp struct {
		DeletedCount int `json:"deleted_count"`
		SkippedCount int `json:"skipped_count"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &deleteResp)
	if deleteResp.DeletedCount != 0 || deleteResp.SkippedCount != 1 {
		t.Fatalf("unexpected non-trashed bulk delete response: %+v", deleteResp)
	}
	if _, err := os.Stat(m3Orig); err != nil {
		t.Fatal("non-trashed original file was removed by bulk delete")
	}

	// Bob cannot permanently delete Alice's trashed items.
	_ = env.doJSON(http.MethodPost, "/api/v1/media/trash/bulk", alice.AccessToken, map[string]any{
		"ids": []string{m1, m2},
	})
	rr = env.doJSON(http.MethodPost, "/api/v1/media/delete/bulk", bob.AccessToken, map[string]any{
		"ids": []string{m1, m2},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("Bob bulk delete failed: %d", rr.Code)
	}
	if _, err := os.Stat(m1Orig); err != nil {
		t.Fatal("IDOR failure: Bob deleted Alice's original file")
	}
	if env.mediaTrashedAt(t, alice.AccessToken, m1) == nil {
		t.Fatal("IDOR failure: Bob removed Alice's media record")
	}

	// Alice permanently deletes her trashed items; records and files must disappear.
	rr = env.doJSON(http.MethodPost, "/api/v1/media/delete/bulk", alice.AccessToken, map[string]any{
		"ids": []string{m1, m2},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("bulk delete failed: %d %s", rr.Code, rr.Body.String())
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &deleteResp)
	if deleteResp.DeletedCount != 2 || deleteResp.SkippedCount != 0 {
		t.Fatalf("unexpected bulk delete response: %+v", deleteResp)
	}
	for _, id := range []string{m1, m2} {
		if rr := env.doJSON(http.MethodGet, "/api/v1/media/"+id, alice.AccessToken, nil); rr.Code != http.StatusNotFound {
			t.Fatalf("media %s still visible after bulk delete: %d", id, rr.Code)
		}
	}
	for _, path := range []string{m1Orig, m2Orig, m1Thumb, m2Thumb} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("file %s was not removed by bulk delete", path)
		}
	}
	if _, err := os.Stat(m3Orig); err != nil {
		t.Fatal("unselected original file was removed")
	}
}

func TestQRSingleUseAndReplayDetection(t *testing.T) {
	env := newTestEnv(t)
	adminID := env.createUser(t, "Owner", "owner@example.test", "admin", "VeryStrongPass!1", true)

	// Issue single-use QR token.
	_, rawToken, _, err := env.authSvc.CreateInviteQRToken(context.Background(), adminID, adminID, 5*time.Minute, "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("CreateInviteQRToken: %v", err)
	}

	// First exchange succeeds.
	rr := env.doJSON(http.MethodPost, "/api/v1/auth/qr/exchange", "", map[string]string{
		"token":       rawToken,
		"device_name": "Pixel 9",
		"app_version": "1.0.0",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on first QR exchange, got %d: %s", rr.Code, rr.Body.String())
	}
	var pair auth.TokenPair
	if err := json.Unmarshal(rr.Body.Bytes(), &pair); err != nil {
		t.Fatalf("unmarshal token pair: %v", err)
	}
	if pair.AccessToken == "" || pair.RefreshToken == "" {
		t.Fatal("missing tokens in response")
	}

	// Second exchange MUST fail (single-use replay protection).
	rr2 := env.doJSON(http.MethodPost, "/api/v1/auth/qr/exchange", "", map[string]string{
		"token":       rawToken,
		"device_name": "Evil Phone",
	})
	if rr2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on QR replay, got %d", rr2.Code)
	}

	// Refresh rotates cleanly.
	rr3 := env.doJSON(http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": pair.RefreshToken,
	})
	if rr3.Code != http.StatusOK {
		t.Fatalf("expected 200 on refresh, got %d: %s", rr3.Code, rr3.Body.String())
	}
	var pair2 auth.TokenPair
	_ = json.Unmarshal(rr3.Body.Bytes(), &pair2)

	// Replaying the OLD refresh token MUST revoke the entire device session chain!
	rr4 := env.doJSON(http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": pair.RefreshToken,
	})
	if rr4.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on refresh replay, got %d", rr4.Code)
	}

	// Even the NEW access token MUST now be revoked because the chain was compromised!
	rr5 := env.doJSON(http.MethodGet, "/api/v1/me", pair2.AccessToken, nil)
	if rr5.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on access token after replay revocation, got %d", rr5.Code)
	}
}

func TestPasswordFallbackGatingAndAdminRBAC(t *testing.T) {
	env := newTestEnv(t)
	_ = env.createUser(t, "Admin", "admin@example.test", "admin", "AdminSecretPass123", true)
	_ = env.createUser(t, "QR User", "qruser@example.test", "user", "UnusedSecretPass123", false)
	_ = env.createUser(t, "Regular", "reg@example.test", "user", "RegularSecretPass123", true)

	// Password login disabled for qruser must fail.
	rr := env.doJSON(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"email":    "qruser@example.test",
		"password": "UnusedSecretPass123",
	})
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when password fallback disabled, got %d", rr.Code)
	}

	// Regular user can log in when enabled, but gets 403 on /api/v1/admin/*.
	rr = env.doJSON(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"email":    "reg@example.test",
		"password": "RegularSecretPass123",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for regular login, got %d", rr.Code)
	}
	var regPair auth.TokenPair
	_ = json.Unmarshal(rr.Body.Bytes(), &regPair)

	rrAdmin := env.doJSON(http.MethodGet, "/api/v1/admin/users", regPair.AccessToken, nil)
	if rrAdmin.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin accessing admin API, got %d", rrAdmin.Code)
	}

	// Health endpoint must be minimal.
	rrHealth := env.doJSON(http.MethodGet, "/healthz", "", nil)
	if rrHealth.Code != http.StatusOK || rrHealth.Body.String() != "{\"status\":\"ok\"}\n" {
		t.Fatalf("unexpected /healthz response: %d %q", rrHealth.Code, rrHealth.Body.String())
	}
}

func TestChunkedUploadIntegrityIDORAndCleanup(t *testing.T) {
	env := newTestEnv(t)
	_ = env.createUser(t, "Alice", "alice@example.test", "user", "AliceStrongPass1!", true)
	_ = env.createUser(t, "Bob", "bob@example.test", "user", "BobStrongPass1!!", true)

	var alicePair, bobPair auth.TokenPair
	_ = json.Unmarshal(env.doJSON(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"email": "alice@example.test", "password": "AliceStrongPass1!",
	}).Body.Bytes(), &alicePair)
	_ = json.Unmarshal(env.doJSON(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"email": "bob@example.test", "password": "BobStrongPass1!!",
	}).Body.Bytes(), &bobPair)

	origBytes := makeTestJPEG(t, 400, 300)
	expectedSHA := shaHex(origBytes)

	// Create chunked upload session for Alice.
	rrCreate := env.doJSON(http.MethodPost, "/api/v1/uploads", alicePair.AccessToken, map[string]any{
		"expected_size":     len(origBytes),
		"expected_sha256":   expectedSHA,
		"original_filename": "../../evil/IMG_2026.jpg",
		"mime_type":         "image/jpeg",
		"metadata": map[string]any{
			"bucket_display_name": "Camera",
			"relative_path":       "DCIM/Camera/",
			"date_taken_ms":       time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).UnixMilli(),
		},
	})
	if rrCreate.Code != http.StatusCreated {
		t.Fatalf("create upload failed: %d %s", rrCreate.Code, rrCreate.Body.String())
	}
	var created struct {
		UploadID string `json:"upload_id"`
	}
	_ = json.Unmarshal(rrCreate.Body.Bytes(), &created)

	// IDOR check: Bob cannot inspect Alice's upload session.
	if rr := env.doJSON(http.MethodGet, "/api/v1/uploads/"+created.UploadID, bobPair.AccessToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("IDOR failure: Bob saw Alice upload, got %d", rr.Code)
	}

	// Upload in 2 chunks.
	mid := len(origBytes) / 2
	sendChunk := func(offset int, data []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/uploads/"+created.UploadID, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+alicePair.AccessToken)
		req.Header.Set("Upload-Offset", strconv.Itoa(offset))
		req.Header.Set("Content-Type", "application/offset+octet-stream")
		req.RemoteAddr = "127.0.0.1:45678"
		rr := httptest.NewRecorder()
		env.handler.ServeHTTP(rr, req)
		return rr
	}

	if rr := sendChunk(0, origBytes[:mid]); rr.Code != http.StatusNoContent {
		t.Fatalf("chunk 1 failed: %d %s", rr.Code, rr.Body.String())
	}
	// Wrong offset must return 409 Conflict with current offset.
	if rr := sendChunk(0, origBytes[:10]); rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 offset mismatch, got %d", rr.Code)
	}
	if rr := sendChunk(mid, origBytes[mid:]); rr.Code != http.StatusNoContent {
		t.Fatalf("chunk 2 failed: %d %s", rr.Code, rr.Body.String())
	}

	// Finalize and verify SHA-256.
	rrDone := env.doJSON(http.MethodPost, "/api/v1/uploads/"+created.UploadID+"/complete", alicePair.AccessToken, nil)
	if rrDone.Code != http.StatusCreated {
		t.Fatalf("complete failed: %d %s", rrDone.Code, rrDone.Body.String())
	}
	var media api.MediaItem
	_ = json.Unmarshal(rrDone.Body.Bytes(), &media)
	if media.SHA256 != expectedSHA {
		t.Fatalf("sha mismatch: got %s want %s", media.SHA256, expectedSHA)
	}
	if media.OriginalFilename != "IMG_2026.jpg" {
		t.Fatalf("expected sanitized filename IMG_2026.jpg, got %s", media.OriginalFilename)
	}

	// Verify duplicate upload returns 200 duplicate without storing twice.
	rrDup := env.doJSON(http.MethodPost, "/api/v1/uploads", alicePair.AccessToken, map[string]any{
		"expected_size":     len(origBytes),
		"expected_sha256":   expectedSHA,
		"original_filename": "IMG_2026.jpg",
		"mime_type":         "image/jpeg",
	})
	if rrDup.Code != http.StatusOK {
		t.Fatalf("expected 200 duplicate, got %d %s", rrDup.Code, rrDup.Body.String())
	}

	// Serve original bytes & verify bit-for-bit equality + security headers.
	rrOrig := env.doJSON(http.MethodGet, "/api/v1/media/"+media.ID+"/original", alicePair.AccessToken, nil)
	if rrOrig.Code != http.StatusOK {
		t.Fatalf("serve original failed: %d", rrOrig.Code)
	}
	if !bytes.Equal(rrOrig.Body.Bytes(), origBytes) {
		t.Fatal("downloaded original bytes are NOT bit-for-bit identical!")
	}
	if rrOrig.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing nosniff header")
	}

	// Range request support check.
	reqRange := httptest.NewRequest(http.MethodGet, "/api/v1/media/"+media.ID+"/original", nil)
	reqRange.Header.Set("Authorization", "Bearer "+alicePair.AccessToken)
	reqRange.Header.Set("Range", "bytes=0-15")
	rrRange := httptest.NewRecorder()
	env.handler.ServeHTTP(rrRange, reqRange)
	if rrRange.Code != http.StatusPartialContent || !bytes.Equal(rrRange.Body.Bytes(), origBytes[:16]) {
		t.Fatalf("Range request failed: code=%d len=%d", rrRange.Code, rrRange.Body.Len())
	}

	// Thumbnail is served separately and MUST NOT mutate the original file.
	rrThumb := env.doJSON(http.MethodGet, "/api/v1/media/"+media.ID+"/thumbnail", alicePair.AccessToken, nil)
	if rrThumb.Code != http.StatusOK || rrThumb.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("thumbnail fetch failed: %d %s", rrThumb.Code, rrThumb.Header().Get("Content-Type"))
	}
	rrOrigAfter := env.doJSON(http.MethodGet, "/api/v1/media/"+media.ID+"/original", alicePair.AccessToken, nil)
	if !bytes.Equal(rrOrigAfter.Body.Bytes(), origBytes) {
		t.Fatal("original file changed after thumbnail generation!")
	}

	// IDOR checks: Bob cannot view, download, trash, or delete Alice's media.
	if rr := env.doJSON(http.MethodGet, "/api/v1/media/"+media.ID, bobPair.AccessToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("IDOR failure: Bob viewed Alice media metadata (%d)", rr.Code)
	}
	if rr := env.doJSON(http.MethodGet, "/api/v1/media/"+media.ID+"/original", bobPair.AccessToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("IDOR failure: Bob downloaded Alice original (%d)", rr.Code)
	}
	if rr := env.doJSON(http.MethodPost, "/api/v1/media/"+media.ID+"/trash", bobPair.AccessToken, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("IDOR failure: Bob trashed Alice media (%d)", rr.Code)
	}

	// Corrupted upload checksum mismatch must reject with 422 and clean temp file.
	badBytes := append([]byte(nil), origBytes...)
	badBytes[10] ^= 0xFF
	rrBad := env.doJSON(http.MethodPost, "/api/v1/uploads", alicePair.AccessToken, map[string]any{
		"expected_size":     len(badBytes),
		"expected_sha256":   shaHex(bytes.Repeat([]byte{0x01}, len(badBytes))),
		"original_filename": "corrupt.jpg",
		"mime_type":         "image/jpeg",
	})
	var badCreated struct {
		UploadID string `json:"upload_id"`
	}
	_ = json.Unmarshal(rrBad.Body.Bytes(), &badCreated)
	reqBad := httptest.NewRequest(http.MethodPatch, "/api/v1/uploads/"+badCreated.UploadID, bytes.NewReader(badBytes))
	reqBad.Header.Set("Authorization", "Bearer "+alicePair.AccessToken)
	reqBad.Header.Set("Upload-Offset", "0")
	reqBad.Header.Set("Content-Type", "application/offset+octet-stream")
	rrPatchBad := httptest.NewRecorder()
	env.handler.ServeHTTP(rrPatchBad, reqBad)
	if rrPatchBad.Code != http.StatusNoContent {
		t.Fatalf("bad chunk patch failed: %d", rrPatchBad.Code)
	}
	rrBadComplete := env.doJSON(http.MethodPost, "/api/v1/uploads/"+badCreated.UploadID+"/complete", alicePair.AccessToken, nil)
	if rrBadComplete.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 checksum_mismatch, got %d", rrBadComplete.Code)
	}
	if tempPath, err := env.store.TempPartPath(badCreated.UploadID); err == nil {
		if _, statErr := os.Stat(tempPath); !os.IsNotExist(statErr) {
			t.Fatal("temp file was not cleaned up after checksum mismatch")
		}
	}

	// Synced album "Camera" should exist automatically.
	rrAlbums := env.doJSON(http.MethodGet, "/api/v1/albums", alicePair.AccessToken, nil)
	if rrAlbums.Code != http.StatusOK {
		t.Fatalf("list albums failed: %d", rrAlbums.Code)
	}
	var albumsResp struct {
		Albums []api.Album `json:"albums"`
	}
	_ = json.Unmarshal(rrAlbums.Body.Bytes(), &albumsResp)
	if len(albumsResp.Albums) != 1 || albumsResp.Albums[0].Name != "Camera" || albumsResp.Albums[0].Kind != "synced" {
		t.Fatalf("unexpected auto-synced albums: %+v", albumsResp.Albums)
	}

	// Trash -> Restore -> Trash -> Permanent Delete flow.
	if rr := env.doJSON(http.MethodPost, "/api/v1/media/"+media.ID+"/trash", alicePair.AccessToken, nil); rr.Code != http.StatusOK {
		t.Fatalf("trash failed: %d", rr.Code)
	}
	if rr := env.doJSON(http.MethodPost, "/api/v1/media/"+media.ID+"/restore", alicePair.AccessToken, nil); rr.Code != http.StatusOK {
		t.Fatalf("restore failed: %d", rr.Code)
	}
	// Permanent delete without trashing returns 409 Conflict.
	if rr := env.doJSON(http.MethodDelete, "/api/v1/media/"+media.ID, alicePair.AccessToken, nil); rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 when deleting non-trashed item, got %d", rr.Code)
	}
	_ = env.doJSON(http.MethodPost, "/api/v1/media/"+media.ID+"/trash", alicePair.AccessToken, nil)
	if rr := env.doJSON(http.MethodDelete, "/api/v1/media/"+media.ID, alicePair.AccessToken, nil); rr.Code != http.StatusNoContent {
		t.Fatalf("permanent delete failed: %d", rr.Code)
	}

	// Verify VACUUM INTO backup works cleanly.
	backupPath := filepath.Join(env.tmpDir, "backup.db")
	if err := env.database.Backup(context.Background(), backupPath); err != nil {
		t.Fatalf("VACUUM INTO backup failed: %v", err)
	}
	if info, err := os.Stat(backupPath); err != nil || info.Size() == 0 {
		t.Fatalf("backup file invalid: %v", err)
	}
}

func TestPathTraversalAndCFHeaderTrust(t *testing.T) {
	base := t.TempDir()
	if _, err := storage.SafeJoin(base, "../escape"); err == nil {
		t.Fatal("expected SafeJoin to reject traversal")
	}
	if _, err := storage.SafeJoin(base, "sub/file"); err == nil {
		t.Fatal("expected SafeJoin to reject separator in component")
	}

	rLoop := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rLoop.RemoteAddr = "127.0.0.1:1234"
	rLoop.Header.Set("CF-Connecting-IP", "203.0.113.42")
	if got := auth.ClientIP(rLoop); got != "203.0.113.42" {
		t.Fatalf("expected CF-Connecting-IP from loopback, got %s", got)
	}

	rExt := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rExt.RemoteAddr = "198.51.100.5:1234"
	rExt.Header.Set("CF-Connecting-IP", "203.0.113.42")
	if got := auth.ClientIP(rExt); got != "198.51.100.5" {
		t.Fatalf("expected RemoteAddr when peer is non-loopback, got %s", got)
	}
}

func TestCleanupExpiredUploads(t *testing.T) {
	env := newTestEnv(t)
	uid := env.createUser(t, "CleanupUser", "cleanup@example.test", "user", "CleanStrongPass1!", true)
	uploadID := scrypto.NewUUID()
	tempAbs, err := env.store.CreateTempFile(uploadID)
	if err != nil {
		t.Fatal(err)
	}
	expired := db.FormatTimeUTC(time.Now().UTC().Add(-1 * time.Hour))
	if _, err := env.database.SQL.Exec(`
INSERT INTO upload_sessions (id, user_id, expected_size, received_offset, expected_sha256, chunk_size, mount_id, temp_path, original_filename, mime_type, original_metadata_json, expires_at, created_at, updated_at)
VALUES (?, ?, 100, 10, ?, 1048576, ?, ?, 'a.jpg', 'image/jpeg', '{}', ?, ?, ?)`,
		uploadID, uid, shaHex([]byte("abc")), env.mountID, uploadID+".part", expired, expired, expired); err != nil {
		t.Fatal(err)
	}
	env.srv.CleanupExpired(context.Background())

	if _, err := os.Stat(tempAbs); !os.IsNotExist(err) {
		t.Fatal("expired temp file should have been removed")
	}
	var count int
	_ = env.database.SQL.QueryRow("SELECT COUNT(1) FROM upload_sessions WHERE id = ?", uploadID).Scan(&count)
	if count != 0 {
		t.Fatal("expired upload session row should have been deleted")
	}
}
