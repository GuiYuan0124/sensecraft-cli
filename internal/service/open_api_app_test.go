package service

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"sensecraft-cloud-terminal/internal/app"
	"sensecraft-cloud-terminal/internal/client"
)

var errActivityList = errors.New("activity list down")

func TestBuildAppListQuerySendsUniformType(t *testing.T) {
	q := buildAppListQuery(AppListParams{
		Public:      true,
		Name:        "vision",
		Scene:       "6",
		UniformType: "40",
		Page:        2,
		Length:      12,
	})
	if q.Get("be_public") != "1" {
		t.Fatalf("public plaza must send be_public=1, got %v", q)
	}
	if q.Get("app_name") != "vision" {
		t.Fatalf("want app_name=vision, got %v", q)
	}
	if q.Get("search") != "" || q.Get("name") != "" {
		t.Fatalf("must not send search/name; got %v", q)
	}
	if q.Get("uniform_type") != "40" {
		t.Fatalf("want uniform_type=40 (reCamera), got %v", q)
	}
	if q.Get("scene") != "6" || q.Get("page") != "2" || q.Get("length") != "12" {
		t.Fatalf("unexpected paging/scene: %v", q)
	}
}

func TestBuildAppListQueryOmitsEmptyUniformType(t *testing.T) {
	q := buildAppListQuery(AppListParams{Public: true})
	if q.Get("uniform_type") != "" {
		t.Fatalf("empty uniform_type must be omitted, got %v", q)
	}
	if q.Get("be_public") != "1" {
		t.Fatalf("public still sets be_public, got %v", q)
	}
}

func TestSandboxAppListIncludesUniformType(t *testing.T) {
	q := buildAppListQuery(AppListParams{Public: true, UniformType: "40"})
	raw := sandboxAppList(q)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	list, _ := m["list"].([]any)
	if len(list) != 1 {
		t.Fatalf("want 1 sandbox app, got %d", len(list))
	}
	item, _ := list[0].(map[string]any)
	if item["uniform_type"] != "40" {
		t.Fatalf("sandbox item uniform_type=%v", item["uniform_type"])
	}
}

func TestPrepareAppListQueryPopularFillsFirstActivity(t *testing.T) {
	q, err := prepareAppListQuery(AppListParams{Public: true, Sort: "popular"}, sandboxOngoingActivities(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("sort_by") != "popular" || q.Get("priority_activity_id") != "1" || q.Get("be_public") != "1" {
		t.Fatalf("query=%v", q)
	}
}

func TestPrepareAppListQueryPopularOmitsWhenNoActivity(t *testing.T) {
	q, err := prepareAppListQuery(AppListParams{Sort: "popular"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("sort_by") != "popular" || q.Get("priority_activity_id") != "" {
		t.Fatalf("query=%v", q)
	}
}

func TestPrepareAppListQueryPopularOmitsWhenActivityListFails(t *testing.T) {
	q, err := prepareAppListQuery(AppListParams{Sort: "popular"}, nil, errActivityList)
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("priority_activity_id") != "" {
		t.Fatalf("failed activity list must not pin an id: %v", q)
	}
}

func TestPrepareAppListQueryNewestAndLikesSkipPriority(t *testing.T) {
	for _, sort := range []string{"newest", "likes"} {
		q, err := prepareAppListQuery(AppListParams{Sort: sort}, sandboxOngoingActivities(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if q.Get("sort_by") != sort || q.Get("priority_activity_id") != "" {
			t.Fatalf("sort %s query=%v", sort, q)
		}
		if _, err := prepareAppListQuery(AppListParams{Sort: sort, PriorityActivityID: "1"}, nil, nil); err == nil {
			t.Fatalf("sort %s must reject an explicit priority activity", sort)
		}
	}
}

func TestPrepareAppListQueryTagAndMarks(t *testing.T) {
	q, err := prepareAppListQuery(AppListParams{Public: true, Sort: "popular", PriorityActivityID: "4"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("tag_id") != "" || q.Get("priority_activity_id") != "4" {
		t.Fatalf("tag_id must stay off the query, got %v", q)
	}
}

func TestListAppsSandboxShowsQueryIntent(t *testing.T) {
	s := GetAppService(app.AICmdContext{SandBox: true})
	raw, err := s.ListApps(AppListParams{Public: true, Sort: "popular", Length: 12})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	query, _ := m["sandbox_query"].(map[string]any)
	priority, _ := query["priority_activity_id"].([]any)
	sortBy, _ := query["sort_by"].([]any)
	if _, ok := query["tag_id"]; ok {
		t.Fatalf("tag_id must stay off the query, sandbox_query=%#v", query)
	}
	if len(priority) != 1 || priority[0] != "1" || len(sortBy) != 1 || sortBy[0] != "popular" {
		t.Fatalf("sandbox_query=%#v", query)
	}
}

func TestNormalizeOngoingActivityDropsIncompleteRows(t *testing.T) {
	raw := json.RawMessage(`{"list":[
		{"activity_id":"2","name":"Keep","tag_ids":["1","1","x",3],"guide_url":" https://example.com/g "},
		{"activity_id":"0","name":"Zero"},
		{"name":"No id"},
		{"activity_id":"4"}
	]}`)
	items, err := normalizeActivityListPayload(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ActivityID != 2 || items[0].Name != "Keep" {
		t.Fatalf("items=%#v", items)
	}
	if strings.Join(items[0].TagIDs, ",") != "1,3" {
		t.Fatalf("tags=%v", items[0].TagIDs)
	}
	if items[0].GuideURL != "https://example.com/g" {
		t.Fatalf("guide=%q", items[0].GuideURL)
	}
}

func TestListActivitiesPrintsCurrentWindow(t *testing.T) {
	raw, err := ListPublicActivities("", true)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.List) != 1 {
		t.Fatalf("list=%s", raw)
	}
	item := body.List[0]
	if item["activity_id"] != float64(1) || item["name"] != "Muse Gadget" {
		t.Fatalf("item=%#v", item)
	}
	if item["guide_url"] != "https://codecraft.seeed.cc/hub/application?tab=public" {
		t.Fatalf("guide=%v", item["guide_url"])
	}
	startText, _ := item["start_time"].(string)
	endText, _ := item["end_time"].(string)
	start, errStart := time.Parse(time.RFC3339, startText)
	end, errEnd := time.Parse(time.RFC3339, endText)
	now := time.Now().UTC()
	if errStart != nil || errEnd != nil || start.After(now) || end.Before(now) {
		t.Fatalf("sandbox activity must be joinable now, dates=%v %v", item["start_time"], item["end_time"])
	}
	if _, ok := item["tag_ids"]; ok {
		t.Fatalf("tag_ids must not be shown: %#v", item)
	}
	if strings.Contains(string(raw), "tag_ids") || strings.Contains(string(raw), "device_ids") {
		t.Fatalf("raw=%s", raw)
	}
}

func TestActivityViewsKeepServerRows(t *testing.T) {
	start := int64(1792339200)
	end := int64(1795190399)
	futureStart := int64(1795190400)
	futureEnd := futureStart + 86400
	pastEnd := start - 1
	pastStart := pastEnd - 86400
	views := currentActivityViews([]ongoingActivity{
		{ActivityID: 1, Name: "Now", GuideURL: "https://example.com/now", TagIDs: []string{"9"}, StartTime: &start, EndTime: &end},
		{ActivityID: 2, Name: "Later", StartTime: &futureStart, EndTime: &futureEnd},
		{ActivityID: 3, Name: "Past", StartTime: &pastStart, EndTime: &pastEnd},
		{ActivityID: 4, Name: "No times"},
	})
	if len(views) != 3 {
		t.Fatalf("views=%#v", views)
	}
	if views[0].ActivityID != 1 || views[0].GuideURL != "https://example.com/now" {
		t.Fatalf("now=%#v", views[0])
	}
	if views[1].ActivityID != 2 || views[2].ActivityID != 3 {
		t.Fatalf("views=%#v", views)
	}
	if views[0].StartTime != "2026-10-18T16:00:00Z" || views[0].EndTime != "2026-11-20T15:59:59Z" {
		t.Fatalf("dates=%s %s", views[0].StartTime, views[0].EndTime)
	}
}

func TestListPublicActivitiesOmitsKey(t *testing.T) {
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/openapi/activity/list" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": "0",
			"data": map[string]any{"list": []any{
				map[string]any{
					"activity_id": "1", "name": "Now", "guide_url": "https://example.com/now",
					"tag_ids": []any{"1"}, "start_time": ongoingStartUnix(), "end_time": ongoingEndUnix(),
				},
				map[string]any{
					"activity_id": "2", "name": "Later",
					"start_time": futureStartUnix(), "end_time": futureEndUnix(),
				},
				map[string]any{
					"activity_id": "3", "name": "Past",
					"start_time": pastStartUnix(), "end_time": pastEndUnix(),
				},
			}},
		})
	}))
	t.Cleanup(srv.Close)

	raw, err := (AppService{
		client:     client.NewAIApiClientAt(srv.URL+"/openapi", srv.Client()),
		remoteType: "Global",
	}).ListActivities()
	if err != nil {
		t.Fatal(err)
	}
	if sawAuth != "" {
		t.Fatalf("auth=%q", sawAuth)
	}
	var body struct {
		List []map[string]any `json:"list"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.List) != 1 || body.List[0]["name"] != "Now" {
		t.Fatalf("only joinable activities should remain, list=%s", raw)
	}
}

func ongoingStartUnix() string {
	return strconvUnix(time.Now().Add(-time.Hour).Unix())
}

func ongoingEndUnix() string {
	return strconvUnix(time.Now().Add(time.Hour).Unix())
}

func futureStartUnix() string {
	return strconvUnix(time.Now().Add(24 * time.Hour).Unix())
}

func futureEndUnix() string {
	return strconvUnix(time.Now().Add(48 * time.Hour).Unix())
}

func pastStartUnix() string {
	return strconvUnix(time.Now().Add(-48 * time.Hour).Unix())
}

func pastEndUnix() string {
	return strconvUnix(time.Now().Add(-24 * time.Hour).Unix())
}

func strconvUnix(n int64) string {
	return strconv.FormatInt(n, 10)
}

func TestCloneNameAndRefuse(t *testing.T) {
	s := GetAppService(app.AICmdContext{SandBox: true})
	if _, err := s.CloneApp(AppCloneParams{AppID: "noclone-app", Yes: true}); err == nil || !strings.Contains(err.Error(), "cloning is not allowed") {
		t.Fatalf("got %v", err)
	}
	raw, err := s.CloneApp(AppCloneParams{AppID: "sandbox-app-1", Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m["app_name"] != "Clone_Sandbox Vision App" {
		t.Fatalf("name=%v", m["app_name"])
	}
	if m["app_id"] != "sandbox-cloned-app" {
		t.Fatalf("id=%v", m["app_id"])
	}
	detail, _ := m["detail_url"].(string)
	if !strings.Contains(detail, "/view-application/sandbox-cloned-app-clone_sandbox-vision-app") || strings.Contains(detail, "?") {
		t.Fatalf("detail=%s", detail)
	}
	if _, ok := m["be_public"]; ok {
		t.Fatalf("clone must not copy be_public: %#v", m)
	}
}

func TestWithdrawRequiresReview(t *testing.T) {
	s := GetAppService(app.AICmdContext{SandBox: true})
	if _, err := s.WithdrawApp(AppDeleteParams{AppID: "published-app", Yes: true}); err == nil || !strings.Contains(err.Error(), "unpublish") {
		t.Fatalf("public got %v", err)
	}
	if _, err := s.WithdrawApp(AppDeleteParams{AppID: "sandbox-app-1", Yes: true}); err == nil || !strings.Contains(err.Error(), "无需撤回") {
		t.Fatalf("private got %v", err)
	}
	raw, err := s.WithdrawApp(AppDeleteParams{AppID: "review-app", Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m["app_id"] != "review-app" || m["be_public"] != float64(0) {
		t.Fatalf("got %#v", m)
	}
}

func TestFilterJoinableActivitiesKeepsCurrentWindow(t *testing.T) {
	now := time.Now().Unix()
	startNow := now - 60
	endNow := now + 60
	futureStart := now + 3600
	futureEnd := now + 7200
	pastStart := now - 7200
	pastEnd := now - 3600
	got := filterJoinableActivities([]ongoingActivity{
		{ActivityID: 1, Name: "Now", StartTime: &startNow, EndTime: &endNow},
		{ActivityID: 2, Name: "Later", StartTime: &futureStart, EndTime: &futureEnd},
		{ActivityID: 3, Name: "Past", StartTime: &pastStart, EndTime: &pastEnd},
		{ActivityID: 4, Name: "No times"},
	}, now)
	if len(got) != 1 || got[0].ActivityID != 1 {
		t.Fatalf("got=%#v", got)
	}
}

func TestPrefixRunes(t *testing.T) {
	if got := prefixRunes("abcdef", 4); got != "abcd" {
		t.Fatalf("got %q", got)
	}
	if got := prefixRunes("中文名称", 2); got != "中文" {
		t.Fatalf("got %q", got)
	}
}
