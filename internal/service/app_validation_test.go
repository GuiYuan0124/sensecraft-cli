package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sensecraft-cloud-terminal/internal/app"
	"sensecraft-cloud-terminal/internal/config"
)

func TestValidateAppInfoPatchEmptyName(t *testing.T) {
	err := validateAppInfoPatch(map[string]any{"app_name": ""})
	if err == nil || !strings.Contains(err.Error(), "app_name is required") {
		t.Fatalf("got %v", err)
	}
}

func TestValidateAppInfoPatchExcerpt(t *testing.T) {
	if err := validateAppInfoPatch(map[string]any{"excerpt": ""}); err == nil {
		t.Fatal("expected empty excerpt rejection")
	}
	long := strings.Repeat("摘", 301)
	err := validateAppInfoPatch(map[string]any{"excerpt": long})
	if err == nil || !strings.Contains(err.Error(), "300") {
		t.Fatalf("got %v", err)
	}
	if err := validateAppInfoPatch(map[string]any{"excerpt": strings.Repeat("摘", 300)}); err != nil {
		t.Fatal(err)
	}
}

func TestValidateAppInfoPatchSceneAllowImages(t *testing.T) {
	if err := validateAppInfoPatch(map[string]any{"scene": ""}); err == nil {
		t.Fatal("expected empty scene rejection")
	}
	if err := validateAppInfoPatch(map[string]any{"scene": nil}); err == nil {
		t.Fatal("expected null scene rejection")
	}
	if err := validateAppInfoPatch(map[string]any{"allow_clone": nil}); err == nil {
		t.Fatal("expected null allow_clone rejection")
	}
	if err := validateAppInfoPatch(map[string]any{"allow_clone": -1}); err == nil {
		t.Fatal("expected allow_clone=-1 rejection")
	}
	if err := validateAppInfoPatch(map[string]any{"allow_clone": 2}); err == nil {
		t.Fatal("expected allow_clone=2 rejection")
	}
	if err := validateAppInfoPatch(map[string]any{"allow_commerce": 1}); err != nil {
		t.Fatal(err)
	}
	if err := validateAppInfoPatch(map[string]any{"images": nil}); err == nil {
		t.Fatal("expected null images rejection")
	}
	if err := validateAppInfoPatch(map[string]any{"images": []any{}}); err == nil {
		t.Fatal("expected empty images rejection")
	}
	if err := validateAppInfoPatch(map[string]any{"images": []any{"not-a-url"}}); err == nil {
		t.Fatal("expected invalid URL rejection")
	}
	if err := validateAppInfoPatch(map[string]any{
		"images": []any{"https://sensecraft-statics.seeed.cc/refer/pic/x.png"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateAppRejectsEmptyName(t *testing.T) {
	s := sandboxAppSvc()
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	payload := `{"app_name":"","excerpt":"ok","scene":"1","allow_clone":1,"allow_commerce":0,"images":["https://example.invalid/a.png"]}`
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.UpdateApp(AppUpdateParams{AppID: "sandbox-app-1", FromJSON: path, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "app_name is required") {
		t.Fatalf("got %v", err)
	}
}

func TestUpdateAppRejectsLongExcerpt(t *testing.T) {
	s := sandboxAppSvc()
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	body := map[string]any{
		"app_name":       "边界限制测试应用",
		"excerpt":        strings.Repeat("摘", 301),
		"scene":          "1",
		"allow_clone":    1,
		"allow_commerce": 0,
		"images":         []string{"https://example.invalid/a.png"},
	}
	raw, _ := json.Marshal(body)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.UpdateApp(AppUpdateParams{AppID: "sandbox-app-1", FromJSON: path, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "excerpt max length") {
		t.Fatalf("got %v", err)
	}
}

func TestUpdateAppRejectsInvalidScene(t *testing.T) {
	s := sandboxAppSvc()
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	payload := `{"scene":"INVALID_SCENE"}`
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.UpdateApp(AppUpdateParams{AppID: "sandbox-app-1", FromJSON: path, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "app_scenarios_array") {
		t.Fatalf("got %v", err)
	}
}

func TestNormalizeSourceRepoURL(t *testing.T) {
	ok, err := normalizeSourceRepoURL("https://www.github.com/Owner/Repo.git/")
	if err != nil {
		t.Fatal(err)
	}
	if ok != "https://github.com/Owner/Repo" {
		t.Fatalf("got %q", ok)
	}
	for _, bad := range []string{
		"",
		"http://github.com/a/b",
		"https://bitbucket.org/a/b",
		"https://user:pass@github.com/a/b",
		"https://github.com/a/b?x=1",
		"https://github.com/a/b#frag",
		"https://github.com/a/b/c",
		"https://github.com/only-one",
		"git@github.com:a/b.git",
	} {
		if _, err := normalizeSourceRepoURL(bad); err == nil || !strings.Contains(err.Error(), "请输入有效的源码仓库地址") {
			t.Fatalf("expected format error for %q, got %v", bad, err)
		}
	}
}

func TestResolveSourceRepoForSave(t *testing.T) {
	_, _, err := resolveSourceRepoForSave(1, nil, false, nil)
	if err == nil || !strings.Contains(err.Error(), "开启允许二次创作后，请填写源码仓库地址") {
		t.Fatalf("expected required error, got %v", err)
	}
	out, apply, err := resolveSourceRepoForSave(1, nil, false, "https://gitee.com/acme/demo.git")
	if err != nil || !apply || out != "https://gitee.com/acme/demo" {
		t.Fatalf("got out=%q apply=%v err=%v", out, apply, err)
	}
	out, apply, err = resolveSourceRepoForSave(0, nil, false, "https://github.com/a/b")
	if err != nil || apply {
		t.Fatalf("clone off untouched should not apply: out=%q apply=%v err=%v", out, apply, err)
	}
	out, apply, err = resolveSourceRepoForSave(0, "", true, "https://github.com/a/b")
	if err != nil || !apply || out != "" {
		t.Fatalf("clone off explicit empty: out=%q apply=%v err=%v", out, apply, err)
	}
	_, apply, err = resolveSourceRepoForSave(1, "https://gitlab.com/org/proj", true, nil)
	if err != nil || !apply {
		t.Fatalf("clone on with patch url: apply=%v err=%v", apply, err)
	}
}

func TestUpdateAppRequiresSourceRepoWhenAllowRemix(t *testing.T) {
	s := sandboxAppSvc()
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	// allow_clone=1 不再要求源码仓
	cloneOnly := `{"app_name":"Clone On","excerpt":"hi","scene":"5","allow_clone":1,"allow_commerce":0,"allow_remix":0,"source_repo_url":"","images":["https://example.invalid/a.png"]}`
	if err := os.WriteFile(path, []byte(cloneOnly), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateApp(AppUpdateParams{AppID: "sandbox-app-1", FromJSON: path, Yes: true}); err != nil {
		t.Fatalf("allow_clone alone must not require source_repo_url: %v", err)
	}
	// allow_remix=1 + 空源码仓应拒绝
	payload := `{"app_name":"Remix On","excerpt":"hi","scene":"5","allow_clone":0,"allow_commerce":0,"allow_remix":1,"source_repo_url":"","images":["https://example.invalid/a.png"]}`
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.UpdateApp(AppUpdateParams{AppID: "sandbox-app-1", FromJSON: path, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "开启允许二次创作后，请填写源码仓库地址") {
		t.Fatalf("got %v", err)
	}
	good := `{"app_name":"Remix On","excerpt":"hi","scene":"5","allow_clone":0,"allow_commerce":0,"allow_remix":1,"source_repo_url":"https://github.com/seeed/demo","images":["https://example.invalid/a.png"]}`
	if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateApp(AppUpdateParams{AppID: "sandbox-app-1", FromJSON: path, Yes: true}); err != nil {
		t.Fatal(err)
	}
}

func TestCreateAppRejectsBadExtraBeforeCreate(t *testing.T) {
	s := GetAppService(app.AICmdContext{
		Ctx:     context.Background(),
		Access:  config.AccessApiConfig{RemoteType: "Global"},
		SandBox: true,
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	payload := `{"app_name":"Ok Name","excerpt":"","scene":"1","allow_clone":1,"allow_commerce":0,"images":["https://example.invalid/a.png"]}`
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.CreateApp(AppCreateParams{FromJSON: path})
	if err == nil || !strings.Contains(err.Error(), "excerpt is required") {
		t.Fatalf("got %v", err)
	}
}

func TestAppFieldsSchemaOmitsRetiredAllowClone(t *testing.T) {
	raw := string(AppFieldsSchema())
	if strings.Contains(raw, "allow_clone") {
		t.Fatalf("app fields must not list retired allow_clone: %s", raw)
	}
}

func TestOmitRetiredAllowClone(t *testing.T) {
	raw := OmitRetiredAllowClone([]byte(`{"app_id":"1","allow_clone":0,"list":[{"allow_clone":"1","app_name":"a"}]}`))
	if strings.Contains(string(raw), "allow_clone") {
		t.Fatalf("public json still has allow_clone: %s", raw)
	}
	if !strings.Contains(string(raw), `"app_id":"1"`) {
		t.Fatalf("lost app_id: %s", raw)
	}
}
