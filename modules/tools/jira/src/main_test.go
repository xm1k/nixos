package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestChooseMany(t *testing.T) {
	dir := t.TempDir()
	// A fake gum checks the command and returns controlled selections.
	script := "#!/bin/sh\n[ \"$1\" = choose ] && [ \"$2\" = --no-limit ] || exit 2\ncat >/dev/null\nprintf '%s' \"$TEST_SELECTION\"\nexit \"${TEST_EXIT:-0}\"\n"
	if err := os.WriteFile(filepath.Join(dir, "gum"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, tc := range []struct {
		name, output, exit string
		want               []int
		wantErr            bool
	}{
		{"multiple", "RE-3\nRE-1\n", "0", []int{2, 0}, false},
		{"duplicate", "RE-1\nRE-1", "0", []int{0}, false},
		{"empty", "", "0", nil, true},
		{"cancelled", "RE-1", "130", nil, true},
		{"unknown", "RE-9", "0", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEST_SELECTION", tc.output)
			t.Setenv("TEST_EXIT", tc.exit)
			got, err := chooseMany("Задачи", []string{"RE-1", "RE-2", "RE-3"})
			if (err != nil) != tc.wantErr || !slices.Equal(got, tc.want) {
				t.Fatalf("chooseMany = %v, %v; want %v, error=%v", got, err, tc.want, tc.wantErr)
			}
		})
	}
	if _, err := chooseMany("Задачи", nil); err == nil {
		t.Fatal("empty options must fail")
	}
	t.Setenv("TEST_SELECTION", "")
	t.Setenv("TEST_EXIT", "0")
	if _, err := chooseMany("Задачи", []string{"RE-1"}); !errors.Is(err, errCancelled) {
		t.Fatalf("empty selection = %v, want cancellation", err)
	}
}

func testCache() *Cache {
	col := func(name string, ids ...string) Column {
		c := Column{Name: name}
		for _, id := range ids {
			c.Statuses = append(c.Statuses, struct{ ID string }{id})
		}
		return c
	}
	return &Cache{
		Columns:          []Column{col("To Do", "1"), col("In Progress", "3"), col("Review", "4"), col("Done", "5", "6")},
		Statuses:         map[string]string{"1": "Open", "3": "In Progress", "4": "In Review", "5": "Closed", "6": "Verified"},
		StatusCategories: map[string]string{"1": "new", "3": "indeterminate", "4": "indeterminate", "5": "done", "6": "indeterminate"},
	}
}

func TestHiddenAndInProgress(t *testing.T) {
	c := testCache()
	c.Issues = []Item{
		{Key: "RE-1", Status: "In Progress", Category: "indeterminate", Type: "Task"},
		{Key: "RE-2", Status: "Verified", Category: "indeterminate"},
		{Key: "RE-3", Status: "Done", Category: "done"},
		{Key: "RE-4", Status: "In Progress", Type: "Epic"},
		{Key: "RE-5", Status: "In Progress", Type: "Task"},
	}
	c.Epics = []Item{{Key: "RE-5"}}
	var got []bool
	for _, is := range c.Issues {
		got = append(got, hidden(is))
	}
	if !slices.Equal(got, []bool{false, true, true, false, false}) {
		t.Errorf("hidden = %v", got)
	}
	if cur := inProgress(c); len(cur) != 1 || cur[0].Key != "RE-1" {
		t.Errorf("inProgress = %v", cur)
	}
}

func TestColumns(t *testing.T) {
	c := testCache()
	for q, want := range map[string]int{"review": 2, "in": 1, "verified": 3, "x": -1, "": -1} {
		if got := c.columnIndex(q); got != want {
			t.Errorf("columnIndex(%q) = %d, want %d", q, got, want)
		}
	}
	if !c.closing("done") || !c.closing("closed") || c.closing("review") {
		t.Error("closing")
	}
	ts := []Transition{{ID: "a", To: Status{ID: "3"}}, {ID: "b", To: Status{ID: "4"}}, {ID: "c", To: Status{ID: "6"}}}
	if s := nextStep(ts, c, 0, 3); s == nil || s.ID != "c" {
		t.Errorf("nextStep into target = %v", s)
	}
	if s := nextStep(ts[:2], c, 0, 3); s == nil || s.ID != "b" {
		t.Errorf("nextStep closest = %v", s)
	}
	if s := nextStep(ts[:1], c, 2, 3); s != nil {
		t.Errorf("nextStep must not go back: %v", s)
	}
}

func TestSaveCacheKeepsNumbers(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	_ = saveCache(&Cache{Issues: []Item{{Key: "A"}, {Key: "B"}}, Epics: []Item{{Key: "E"}}})
	_ = saveCache(&Cache{Issues: []Item{{Key: "C"}, {Key: "B"}, {Key: "E"}, {Key: "F"}}, Epics: []Item{{Key: "E"}, {Key: "F"}}})
	var ids []int
	for _, is := range loadCache().items() {
		ids = append(ids, is.ID)
	}
	if !slices.Equal(ids, []int{1, 2, 3, 4, 3, 4}) {
		t.Errorf("ids = %v", ids)
	}
}

func TestQueue(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	spawnWorker = func() error { return nil }
	a, b := &Op{Kind: "comment", Key: "RE-1", Comment: "x"}, &Op{Kind: "create", Issue: &NewIssue{Summary: "s"}}
	_ = enqueue(a)
	_ = enqueue(b)
	_ = finish(b, Done{Result: "RE-9"}, nil)
	if key, _ := resolveRef("@2"); key != "RE-9" {
		t.Errorf("resolveRef = %q", key)
	}
	if q := loadQueue(); len(q.Pending) != 1 || q.Pending[0].ID != 1 || q.Seq != 2 {
		t.Errorf("queue = %+v", q)
	}
}

func TestReportPeriod(t *testing.T) {
	now := time.Date(2026, 11, 12, 15, 0, 0, 0, time.Local) // Thursday
	since, until, _ := reportPeriod(now, 7, false, true)
	if since.Day() != 2 || until.Day() != 9 {
		t.Errorf("last week = %v – %v", since, until)
	}
	if formatDuration(9000) != "2h 30m" || formatDuration(8*3600) != "1d" {
		t.Error("formatDuration")
	}
}

func TestSwitch(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	spawnWorker = func() error { return nil }
	c := testCache()
	c.Issues = []Item{
		{Key: "RE-1", Status: "In Progress", Type: "Task"},
		{Key: "RE-2", Status: "Open", Type: "Task"},
	}
	if err := saveCache(c); err != nil {
		t.Fatal(err)
	}
	moves := func() (out []string) {
		for _, op := range loadQueue().Pending {
			out = append(out, op.Key+">"+op.Target)
		}
		return out
	}
	_ = switchTo(&Op{Kind: "move", Key: "RE-1", Target: progressColumn}, false) // already there: nothing to do
	if m := moves(); len(m) != 0 {
		t.Errorf("switch to current = %v", m)
	}
	_ = switchTo(&Op{Kind: "move", Key: "@7", Target: progressColumn}, false)
	if m, want := moves(), []string{"RE-1>Pending", "@7>In Progress"}; !slices.Equal(m, want) {
		t.Errorf("moves = %v, want %v", m, want)
	}
}

func TestIsCurrent(t *testing.T) {
	for arg, want := range map[string]bool{"cur": true, "CUR": true, " current ": true, "3": false, "RE-1": false, "curr": false} {
		if got := isCurrent(arg); got != want {
			t.Errorf("isCurrent(%q) = %v, want %v", arg, got, want)
		}
	}
}

func TestMoveProgressFields(t *testing.T) {
	for _, tc := range []struct {
		name, fields, estimate, version, wantUpdate string
		wantError                                   bool
	}{
		{"missing estimate", `"fixVersions":[{"name":"v1"}]`, "", "", "", true},
		{"missing version", `"timeoriginalestimate":3600`, "", "", "", true},
		{"existing fields", `"timeoriginalestimate":0,"fixVersions":[{"name":"v1"}]`, "2h", "v2", "", false},
		{"fill both", "", "2h", "v2", `{"fields":{"fixVersions":[{"name":"v2"}],"timetracking":{"originalEstimate":"2h"}}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				requests = append(requests, r.Method+" "+r.URL.Path)
				switch {
				case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/transitions"):
					io.WriteString(w, `{"transitions":[{"id":"31","name":"Start Work","to":{"id":"3","name":"In Progress"}}]}`)
				case r.Method == "GET":
					io.WriteString(w, `{"fields":{`+tc.fields+`}}`)
				case r.Method == "PUT":
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != tc.wantUpdate {
						t.Errorf("update body = %s, error = %v", body, err)
					}
				}
			}))
			defer server.Close()
			c := &Client{Config: &Config{URL: server.URL}, hc: *server.Client()}
			op := &Op{Target: "31", Estimate: tc.estimate, FixVersion: tc.version}
			_, err := c.move(op, "RE-1", testCache())
			if (err != nil) != tc.wantError {
				t.Fatalf("move error = %v, want error %v", err, tc.wantError)
			}
			path := issuePath("RE-1")
			want := []string{"GET " + path + "/transitions", "GET " + path}
			if tc.wantUpdate != "" {
				want = append(want, "PUT "+path)
			}
			if !tc.wantError {
				want = append(want, "POST "+path+"/transitions")
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(requests, want) {
				t.Errorf("requests = %v, want %v", requests, want)
			}
		})
	}
}
