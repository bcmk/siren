package checkers

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bcmk/siren/v8/lib/cmdlib"
)

// An online model's profile image is the preview the models endpoint lists for them alone,
// and one it doesn't list gets none.
func TestStripchatQueryProfileImages(t *testing.T) {
	t.Parallel()
	const preview = "https://static-proxy.strpst.com/previews/5/7/b/57b2-full"
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		models := ""
		if r.URL.Query().Get("modelsList") == "alice" && r.URL.Query().Get("limit") == "1" {
			models = `{"username": "Alice", "previewUrl": "` + preview + `"}`
		}
		_, _ = rw.Write([]byte(`{"models": [` + models + `]}`))
	}))
	t.Cleanup(srv.Close)
	c := &StripchatChecker{}
	c.Cfg = &StripchatCheckerConfig{UsersOnlineEndpoint: srv.URL + "/api/models?a=1"}
	c.Client = srv.Client()
	cases := []struct {
		name    string
		modelID string
		want    string
	}{
		{"listed", "alice", preview},
		{"not listed", "bob", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := c.queryProfileImages([]string{tc.modelID})[tc.modelID]; got != tc.want {
				t.Errorf("profile image = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStripchatNicknamePreprocessing(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"nickname", "Alice", "alice"},
		{"link", "https://stripchat.com/Alice", "alice"},
		{"link without scheme", "stripchat.com/Alice", "alice"},
		{"language subdomain and query", "https://de.stripchat.com/Alice?utm_source=x", "alice"},
		{"trailing slash", "https://stripchat.com/Alice/", "alice"},
		{"profile tab", "https://stripchat.com/Alice/profile", "alice"},
		{"timeline tab", "https://stripchat.com/Alice/timeline/", "alice"},
		{"uppercase scheme and host", "HTTPS://STRIPCHAT.COM/Alice", "alice"},
		{"xhamster live", "https://xhamsterlive.com/Alice", "alice"},
		{"category page", "https://stripchat.com/girls/blondes", "https://stripchat.com/girls/blondes"},
		{"another site", "https://example.com/Alice", "https://example.com/alice"},
	}
	c := &StripchatChecker{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := c.NicknamePreprocessing(tc.input)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if again := c.NicknamePreprocessing(got); again != got {
				t.Errorf("a second pass changed %q to %q", got, again)
			}
		})
	}
}

// TestStripchatWentOfflineAt reads wentIdleAt as the end of an offline model's last stream.
func TestStripchatWentOfflineAt(t *testing.T) {
	end := time.Date(2026, 10, 24, 18, 33, 16, 0, time.UTC)
	cam := func(status, wentIdleAt string) string {
		return `{"user": {"user": {"status": "` + status + `", "statusChangedAt": "2026-10-24T18:37:57Z", ` +
			`"wentIdleAt": ` + wentIdleAt + `}}}`
	}
	cases := []struct {
		name string
		body string
		want *time.Time
	}{
		{"off", cam("off", `"2026-10-24T18:33:16Z"`), &end},
		{"idle", cam("idle", `"2026-10-24T18:33:16Z"`), &end},
		{"never approved", cam("off", "null"), nil},
		{"went live in between", cam("public", `"2026-10-24T18:33:16Z"`), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parsed := &stripchatCamResponse{}
			if err := json.Unmarshal([]byte(tc.body), parsed); err != nil {
				t.Fatal(err)
			}
			if got := stripchatWentOfflineAt(parsed); !sameTime(got, tc.want) {
				t.Errorf("end = %v, want %v", got, tc.want)
			}
		})
	}
}

// stripchatTransport mocks Stripchat's user-ids, get-statuses, users and models endpoints.
// It knows alice (1, public), bob (2, offline), dora (4, deleted), fay (6, public)
// and carol, renamed; eve's lookup fails.
type stripchatTransport struct {
	lookups        []string
	askedIDs       []int64
	askedUsers     []string
	statusRequests int
	modelsRequests int
	failStatuses   bool
}

func (t *stripchatTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	const userIDs = "/api/front/users/user-ids/"
	const users = "/api/front/v2/users/"
	switch {
	case strings.HasPrefix(req.URL.Path, userIDs):
		nickname := strings.TrimPrefix(req.URL.Path, userIDs)
		t.lookups = append(t.lookups, nickname)
		switch nickname {
		case "alice":
			return stripchatResponseOf(http.StatusOK, `{"id": 1}`)
		case "bob":
			return stripchatResponseOf(http.StatusOK, `{"id": 2}`)
		case "carol":
			return stripchatResponseOf(http.StatusOK, `{"id": 3, "newUsername": "caroline"}`)
		case "dora":
			return stripchatResponseOf(http.StatusOK, `{"id": 4}`)
		case "fay":
			return stripchatResponseOf(http.StatusOK, `{"id": 6}`)
		case "eve":
			return stripchatResponseOf(http.StatusInternalServerError, "")
		}
		return stripchatResponseOf(http.StatusNotFound, "")
	case req.URL.Path == "/api/front/models/get-statuses":
		t.statusRequests++
		if t.failStatuses {
			return stripchatResponseOf(http.StatusInternalServerError, "")
		}
		var body struct {
			IDs []int64 `json:"ids"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		t.askedIDs = append(t.askedIDs, body.IDs...)
		var statuses []string
		for _, id := range []int64{1, 6} {
			if slices.Contains(body.IDs, id) {
				statuses = append(statuses, fmt.Sprintf(`{"id": %d, "status": "public"}`, id))
			}
		}
		return stripchatResponseOf(http.StatusOK, `{"statuses": [`+strings.Join(statuses, ",")+`]}`)
	case strings.HasPrefix(req.URL.Path, users):
		id := strings.TrimPrefix(req.URL.Path, users)
		t.askedUsers = append(t.askedUsers, id)
		return stripchatResponseOf(http.StatusOK, `{"item": {"isModel": true, "isDeleted": `+
			strconv.FormatBool(id == "4")+`}}`)
	case req.URL.Path == "/api/models":
		t.modelsRequests++
		var models []string
		for _, nickname := range strings.Split(req.URL.Query().Get("modelsList"), ",") {
			if nickname == "alice" || nickname == "fay" {
				models = append(models, fmt.Sprintf(`{"username": %q, "previewUrl": "https://p/%s"}`,
					strings.ToUpper(nickname[:1])+nickname[1:],
					nickname))
			}
		}
		return stripchatResponseOf(http.StatusOK, `{"models": [`+strings.Join(models, ",")+`]}`)
	}
	return stripchatResponseOf(http.StatusNotFound, "")
}

func stripchatResponseOf(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

// stripchatTestCachedID is a cached ID as the test compares it,
// its times "as cached", "now" or "in a TTL"
type stripchatTestCachedID struct {
	id         int64
	found      bool
	expires    string
	lastAccess string
}

// The checker asks get-statuses about all the models in one request and caches their IDs
func TestStripchatQueryReliableStatuses(t *testing.T) {
	const offlineOrNotFound = cmdlib.StatusOffline | cmdlib.StatusNotFound
	valid := time.Now().Add(time.Hour)
	expired := time.Now().Add(-time.Second)
	cases := []struct {
		name           string
		cached         map[string]stripchatCachedID
		nicknames      []string
		extras         Extras
		failStatuses   bool
		wantStatuses   map[string]cmdlib.StatusKind
		wantProfiles   map[string]string
		wantLookups    []string
		wantAskedIDs   []int64
		wantAskedUsers []string
		wantCached     map[string]stripchatTestCachedID
	}{
		{
			name:      "uncached nicknames are looked up",
			nicknames: []string{"alice", "bob", "carol", "dave", "eve", "fay"},
			extras:    ExtraImages,
			wantStatuses: map[string]cmdlib.StatusKind{
				"alice": cmdlib.StatusOnline,
				"bob":   offlineOrNotFound,
				"carol": offlineOrNotFound,
				"dave":  offlineOrNotFound,
				"eve":   cmdlib.StatusUnknown,
				"fay":   cmdlib.StatusOnline,
			},
			wantProfiles: map[string]string{"alice": "https://p/alice", "fay": "https://p/fay"},
			wantLookups:  []string{"alice", "bob", "carol", "dave", "eve", "fay"},
			wantAskedIDs: []int64{1, 2, 6},
			wantCached: map[string]stripchatTestCachedID{
				"alice": {id: 1, found: true, expires: "in a TTL", lastAccess: "now"},
				"bob":   {id: 2, found: true, expires: "in a TTL", lastAccess: "now"},
				"carol": {expires: "in a TTL", lastAccess: "now"},
				"dave":  {expires: "in a TTL", lastAccess: "now"},
				"fay":   {id: 6, found: true, expires: "in a TTL", lastAccess: "now"},
			},
		},
		{
			name:      "offline is told from not found when asked to",
			nicknames: []string{"alice", "bob", "carol", "dora"},
			extras:    ExtraOfflineNotFound,
			wantStatuses: map[string]cmdlib.StatusKind{
				"alice": cmdlib.StatusOnline,
				"bob":   cmdlib.StatusOffline,
				"carol": cmdlib.StatusNotFound,
				"dora":  cmdlib.StatusNotFound,
			},
			wantProfiles:   map[string]string{"alice": ""},
			wantLookups:    []string{"alice", "bob", "carol", "dora"},
			wantAskedIDs:   []int64{1, 2, 4},
			wantAskedUsers: []string{"2", "4"},
			wantCached: map[string]stripchatTestCachedID{
				"alice": {id: 1, found: true, expires: "in a TTL", lastAccess: "now"},
				"bob":   {id: 2, found: true, expires: "in a TTL", lastAccess: "now"},
				"carol": {expires: "in a TTL", lastAccess: "now"},
				"dora":  {id: 4, found: true, expires: "in a TTL", lastAccess: "now"},
			},
		},
		{
			name: "cached IDs are not looked up",
			cached: map[string]stripchatCachedID{
				"alice": {id: 1, found: true, expires: valid},
				"bob":   {id: 2, found: true, expires: valid},
			},
			nicknames:    []string{"alice", "bob"},
			wantStatuses: map[string]cmdlib.StatusKind{"alice": cmdlib.StatusOnline, "bob": offlineOrNotFound},
			wantProfiles: map[string]string{"alice": ""},
			wantAskedIDs: []int64{1, 2},
			wantCached: map[string]stripchatTestCachedID{
				"alice": {id: 1, found: true, expires: "as cached", lastAccess: "now"},
				"bob":   {id: 2, found: true, expires: "as cached", lastAccess: "now"},
			},
		},
		{
			name: "one expired ID is looked up per query, the one that expired first",
			cached: map[string]stripchatCachedID{
				"alice": {id: 1, found: true, expires: expired.Add(-time.Second)},
				"bob":   {id: 9, found: true, expires: expired},
			},
			nicknames:    []string{"bob", "alice"},
			wantStatuses: map[string]cmdlib.StatusKind{"alice": cmdlib.StatusOnline, "bob": offlineOrNotFound},
			wantProfiles: map[string]string{"alice": ""},
			wantLookups:  []string{"alice"},
			wantAskedIDs: []int64{1, 9},
			wantCached: map[string]stripchatTestCachedID{
				"alice": {id: 1, found: true, expires: "in a TTL", lastAccess: "now"},
				"bob":   {id: 9, found: true, expires: "as cached", lastAccess: "now"},
			},
		},
		{
			name:         "a failed refresh leaves the expired ID cached, due after the other expired ones",
			cached:       map[string]stripchatCachedID{"eve": {id: 5, found: true, expires: expired}},
			nicknames:    []string{"eve"},
			wantStatuses: map[string]cmdlib.StatusKind{"eve": offlineOrNotFound},
			wantLookups:  []string{"eve"},
			wantAskedIDs: []int64{5},
			wantCached: map[string]stripchatTestCachedID{
				"eve": {id: 5, found: true, expires: "now", lastAccess: "now"},
			},
		},
		{
			name: "an expired ID serves until its turn, however long ago it expired",
			cached: map[string]stripchatCachedID{
				"alice": {id: 1, found: true, expires: expired.Add(-stripchatIDTTL - time.Second)},
				"bob":   {id: 2, found: true, expires: expired.Add(-stripchatIDTTL)},
			},
			nicknames:    []string{"alice", "bob"},
			wantStatuses: map[string]cmdlib.StatusKind{"alice": cmdlib.StatusOnline, "bob": offlineOrNotFound},
			wantProfiles: map[string]string{"alice": ""},
			wantLookups:  []string{"alice"},
			wantAskedIDs: []int64{1, 2},
			wantCached: map[string]stripchatTestCachedID{
				"alice": {id: 1, found: true, expires: "in a TTL", lastAccess: "now"},
				"bob":   {id: 2, found: true, expires: "as cached", lastAccess: "now"},
			},
		},
		{
			name: "an ID not accessed for a TTL is evicted, whenever it expired",
			cached: map[string]stripchatCachedID{
				"alice": {id: 1, found: true, expires: valid},
				"bob":   {id: 2, found: true, expires: expired.Add(-stripchatIDTTL), lastAccess: expired},
				"zed":   {id: 7, found: true, expires: expired, lastAccess: expired.Add(-stripchatIDTTL)},
			},
			nicknames:    []string{"alice"},
			wantStatuses: map[string]cmdlib.StatusKind{"alice": cmdlib.StatusOnline},
			wantProfiles: map[string]string{"alice": ""},
			wantAskedIDs: []int64{1},
			wantCached: map[string]stripchatTestCachedID{
				"alice": {id: 1, found: true, expires: "as cached", lastAccess: "now"},
				"bob":   {id: 2, found: true, expires: "as cached", lastAccess: "as cached"},
			},
		},
		{
			name:         "a nickname cached with no model is not asked about",
			cached:       map[string]stripchatCachedID{"dave": {expires: valid}},
			nicknames:    []string{"dave"},
			extras:       ExtraOfflineNotFound,
			wantStatuses: map[string]cmdlib.StatusKind{"dave": cmdlib.StatusNotFound},
			wantCached:   map[string]stripchatTestCachedID{"dave": {expires: "as cached", lastAccess: "now"}},
		},
		{
			name:         "a failed get-statuses leaves the models' statuses unknown",
			cached:       map[string]stripchatCachedID{"alice": {id: 1, found: true, expires: valid}},
			nicknames:    []string{"alice"},
			failStatuses: true,
			wantStatuses: map[string]cmdlib.StatusKind{"alice": cmdlib.StatusUnknown},
			wantCached: map[string]stripchatTestCachedID{
				"alice": {id: 1, found: true, expires: "as cached", lastAccess: "now"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &stripchatTransport{failStatuses: tc.failStatuses}
			c := &StripchatChecker{ids: map[string]stripchatCachedID{}}
			maps.Copy(c.ids, tc.cached)
			c.Cfg = &StripchatCheckerConfig{UsersOnlineEndpoint: "https://models.test/api/models"}
			c.Client = &http.Client{Transport: tr}
			start := time.Now()
			statuses, err := c.QueryReliableStatuses(tc.nicknames, tc.extras)
			end := time.Now()
			if err != nil {
				t.Fatal(err)
			}
			gotStatuses := map[string]cmdlib.StatusKind{}
			gotProfiles := map[string]string{}
			for nickname, info := range statuses {
				gotStatuses[nickname] = info.Status
				if info.Status == cmdlib.StatusOnline {
					gotProfiles[nickname] = info.ProfileImageURL
				}
			}
			if !reflect.DeepEqual(gotStatuses, tc.wantStatuses) {
				t.Errorf("statuses = %v, want %v", gotStatuses, tc.wantStatuses)
			}
			if !maps.Equal(gotProfiles, tc.wantProfiles) {
				t.Errorf("profile images = %v, want %v", gotProfiles, tc.wantProfiles)
			}
			if tr.statusRequests > 1 || tr.modelsRequests > 1 {
				t.Errorf(
					"get-statuses requests = %d, models requests = %d, want at most one each",
					tr.statusRequests,
					tr.modelsRequests)
			}
			if !reflect.DeepEqual(tr.lookups, tc.wantLookups) {
				t.Errorf("lookups = %v, want %v", tr.lookups, tc.wantLookups)
			}
			slices.Sort(tr.askedIDs)
			if !reflect.DeepEqual(tr.askedIDs, tc.wantAskedIDs) {
				t.Errorf("asked IDs = %v, want %v", tr.askedIDs, tc.wantAskedIDs)
			}
			if !reflect.DeepEqual(tr.askedUsers, tc.wantAskedUsers) {
				t.Errorf("asked users = %v, want %v", tr.askedUsers, tc.wantAskedUsers)
			}
			within := func(at, from, to time.Time) bool { return !at.Before(from) && !at.After(to) }
			label := func(at, seeded time.Time) string {
				switch {
				case at.Equal(seeded):
					return "as cached"
				case within(at, start, end):
					return "now"
				case within(at, start.Add(stripchatIDTTL), end.Add(stripchatIDTTL)):
					return "in a TTL"
				}
				return at.String()
			}
			gotCached := map[string]stripchatTestCachedID{}
			for nickname, cached := range c.ids {
				seeded := tc.cached[nickname]
				gotCached[nickname] = stripchatTestCachedID{
					id:         cached.id,
					found:      cached.found,
					expires:    label(cached.expires, seeded.expires),
					lastAccess: label(cached.lastAccess, seeded.lastAccess),
				}
			}
			if !reflect.DeepEqual(gotCached, tc.wantCached) {
				t.Errorf("cached = %v, want %v", gotCached, tc.wantCached)
			}
		})
	}
}
