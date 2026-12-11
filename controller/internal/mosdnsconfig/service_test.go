package mosdnsconfig

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/managed-dns/controller/internal/mosdnsclient"
	"github.com/managed-dns/controller/internal/storage"
)

type fakeClient struct {
	status      mosdnsclient.ConfigStatus
	current     mosdnsclient.ConfigFile
	applyErr    error
	validateErr error
}

func (f *fakeClient) ConfigSchema(context.Context) ([]byte, error) {
	return []byte(`{"plugin_types":[]}`), nil
}
func (f *fakeClient) ConfigStatus(context.Context) (mosdnsclient.ConfigStatus, error) {
	return f.status, nil
}
func (f *fakeClient) ConfigCurrent(context.Context) (mosdnsclient.ConfigFile, error) {
	return f.current, nil
}
func (f *fakeClient) ConfigValidate(context.Context, []byte) (mosdnsclient.ConfigValidation, error) {
	if f.validateErr != nil {
		return mosdnsclient.ConfigValidation{}, f.validateErr
	}
	return mosdnsclient.ConfigValidation{Valid: true, ConfigSHA256: f.current.ConfigSHA256}, nil
}
func (f *fakeClient) ConfigApply(_ context.Context, content []byte) (mosdnsclient.ConfigApplyResult, error) {
	if f.applyErr != nil {
		return mosdnsclient.ConfigApplyResult{}, f.applyErr
	}
	data := string(content)
	sum := sha256.Sum256(content)
	sha := hex.EncodeToString(sum[:])
	f.current = mosdnsclient.ConfigFile{ConfigFile: "/etc/mosdns/config.yaml", ConfigSHA256: sha, Content: data}
	f.status.Generation++
	f.status.ConfigSHA256 = sha
	return mosdnsclient.ConfigApplyResult{
		Validation: mosdnsclient.ConfigValidation{Valid: true, ConfigSHA256: sha},
		Reload:     mosdnsclient.ConfigReload{Applied: true, Generation: f.status.Generation, ConfigSHA256: sha},
	}, nil
}
func (f *fakeClient) ConfigWrite(_ context.Context, content []byte) (mosdnsclient.ConfigWriteResult, error) {
	sum := sha256.Sum256(content)
	sha := hex.EncodeToString(sum[:])
	f.current = mosdnsclient.ConfigFile{ConfigFile: "/etc/mosdns/config.yaml", ConfigSHA256: sha, Content: string(content)}
	return mosdnsclient.ConfigWriteResult{ConfigFile: "/etc/mosdns/config.yaml", ConfigSHA256: sha, RestartRequired: true}, nil
}

func testService(t *testing.T) (*Service, *fakeClient) {
	t.Helper()
	store, err := storage.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO admins(id,username,password_hash,created_at_ms,updated_at_ms) VALUES(1,'tester','hash',1,1)`); err != nil {
		t.Fatal(err)
	}
	client := &fakeClient{}
	return New(store.DB(), client), client
}

func sha256Hex(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func TestSnapshotCreatesBaselineVersion(t *testing.T) {
	service, client := testService(t)
	content := "plugins: []\n"
	client.current = mosdnsclient.ConfigFile{ConfigFile: "/etc/mosdns/config.yaml", ConfigSHA256: sha256Hex(content), Content: content}
	snapshot, err := service.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Active == nil || snapshot.Active.ConfigSHA256 != sha256Hex(content) || snapshot.Active.Status != "active" {
		t.Fatalf("active version = %+v", snapshot.Active)
	}
	versions, err := service.Versions(context.Background(), 10)
	if err != nil || len(versions) != 1 {
		t.Fatalf("versions=%v err=%v", versions, err)
	}
}

func TestApplyCreatesAndReusesVersions(t *testing.T) {
	service, _ := testService(t)
	firstContent := "plugins: []\n"
	first, err := service.Apply(context.Background(), ApplyInput{Content: firstContent}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if first.Version.Status != "active" || first.Version.ConfigSHA256 != sha256Hex(firstContent) {
		t.Fatalf("first version = %+v", first.Version)
	}
	secondContent := "plugins: []\n# second\n"
	second, err := service.Apply(context.Background(), ApplyInput{Content: secondContent}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if second.Version.ID == first.Version.ID {
		t.Fatal("second apply reused its own version row")
	}
	versions, err := service.Versions(context.Background(), 10)
	if err != nil || len(versions) != 2 {
		t.Fatalf("versions=%v err=%v", versions, err)
	}
	if versions[0].Status != "active" || versions[1].Status != "superseded" {
		t.Fatalf("version statuses = %+v", versions)
	}

	// Reapplying identical content reuses the existing row instead of failing on
	// the unique config hash.
	again, err := service.Apply(context.Background(), ApplyInput{Content: secondContent}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if again.Version.ID != second.Version.ID {
		t.Fatalf("identical content created a new row: %+v vs %+v", again.Version, second.Version)
	}

	// Stale expected checksum is rejected before touching mosdns.
	if _, err := service.Apply(context.Background(), ApplyInput{Content: "plugins: []\n# third\n", ExpectedSHA256: "deadbeef"}, 1); !errors.Is(err, ErrConfigConflict) {
		t.Fatalf("stale apply error = %v", err)
	}
}

func TestApplyMapsServerChangeAndInvalidConfig(t *testing.T) {
	service, client := testService(t)
	client.applyErr = &mosdnsclient.ConfigError{Status: 409, Code: "SERVER_CONFIG_CHANGED", Message: "listen changed"}
	if _, err := service.Apply(context.Background(), ApplyInput{Content: "plugins: []\n"}, 1); !errors.Is(err, ErrServerRestartRequired) {
		t.Fatalf("server change error = %v", err)
	}
	client.applyErr = nil
	if _, err := service.Apply(context.Background(), ApplyInput{Content: "  \n"}, 1); err == nil {
		t.Fatal("empty config was accepted")
	} else {
		var invalid *InvalidConfigError
		if !errors.As(err, &invalid) {
			t.Fatalf("empty config error = %v", err)
		}
	}
}

func TestRollbackRestoresOldContent(t *testing.T) {
	service, client := testService(t)
	oldContent := "plugins: []\n# old\n"
	oldVersion, err := service.Apply(context.Background(), ApplyInput{Content: oldContent}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Apply(context.Background(), ApplyInput{Content: "plugins: []\n# new\n"}, 1); err != nil {
		t.Fatal(err)
	}
	result, err := service.Rollback(context.Background(), oldVersion.Version.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if result.Version.Status != "active" || result.Version.ID != oldVersion.Version.ID {
		t.Fatalf("rollback version = %+v", result.Version)
	}
	if client.current.Content != oldContent {
		t.Fatalf("rollback did not re-apply old content: %q", client.current.Content)
	}
	if _, err := service.Rollback(context.Background(), 999, 1); !errors.Is(err, ErrVersionNotFound) {
		t.Fatalf("missing version error = %v", err)
	}
}
