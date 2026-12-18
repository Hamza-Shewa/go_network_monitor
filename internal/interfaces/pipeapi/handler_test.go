package pipeapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apptraffic "usage_monitor/internal/app/traffic"
	"usage_monitor/internal/domain/traffic"
)

// fakeQueries answers with fixed data and remembers what it was asked.
type fakeQueries struct {
	from, to time.Time
	step     time.Duration
	app      traffic.AppID
	after    int64
	limit    int
	fail     error
}

var tool = traffic.AppFromPath(`C:\Tool.exe`)

func (f *fakeQueries) Status() apptraffic.Status {
	return apptraffic.Status{StartedAt: time.UnixMilli(1000), Problem: "no rights"}
}

func (f *fakeQueries) Live(after time.Time) ([]traffic.Point, []traffic.Usage) {
	f.after = after.UnixMilli()
	return []traffic.Point{{Start: time.UnixMilli(2000), Bytes: traffic.Bytes{Received: 5, Sent: 6}}}, nil
}

func (f *fakeQueries) UsageByApp(_ context.Context, from, to time.Time) ([]traffic.Usage, error) {
	f.from, f.to = from, to
	return []traffic.Usage{{App: tool, Bytes: traffic.Bytes{Received: 1 << 63, Sent: 2}}}, f.fail
}

func (f *fakeQueries) Series(_ context.Context, from, to time.Time, step time.Duration, app traffic.AppID) ([]traffic.Point, error) {
	f.from, f.to, f.step, f.app = from, to, step, app
	return nil, f.fail
}

func (f *fakeQueries) Alerts(_ context.Context, after int64, limit int) ([]traffic.Alert, error) {
	f.after, f.limit = after, limit
	return []traffic.Alert{{ID: 3, App: tool, At: time.UnixMilli(9), Silent: true}}, f.fail
}

func ask(q Queries, method, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	NewHandler(q).ServeHTTP(w, httptest.NewRequest(method, target, nil))
	return w
}

func TestAnswers(t *testing.T) {
	tests := map[string]string{
		"/v1/status":                     `{"version":1,"startedAt":1000,"problem":"no rights"}`,
		"/v1/live?after=1500":            `{"points":[{"time":2000,"received":5,"sent":6}],"apps":[]}`,
		"/v1/apps?from=0&to=60000":       `[{"app":{"id":"c:\\tool.exe","name":"Tool","path":"C:\\Tool.exe"},"received":9223372036854775808,"sent":2}]`,
		"/v1/series?from=0&to=1&step=60": `[]`,
		"/v1/alerts":                     `[{"id":3,"app":{"id":"c:\\tool.exe","name":"Tool","path":"C:\\Tool.exe"},"time":9,"silent":true}]`,
	}
	for target, want := range tests {
		w := ask(&fakeQueries{}, "GET", target)
		if got := w.Body.String(); w.Code != 200 || got != want {
			t.Errorf("%s = %d %s\nwant %s", target, w.Code, got, want)
		}
	}
}

func TestParametersArePassedOn(t *testing.T) {
	q := &fakeQueries{}
	ask(q, "GET", `/v1/series?from=60000&to=180000&step=120&app=c%3A%5Ctool.exe`)
	if q.from.UnixMilli() != 60000 || q.to.UnixMilli() != 180000 || q.step != 2*time.Minute || q.app != `c:\tool.exe` {
		t.Errorf("series got %+v", q)
	}
	ask(q, "GET", "/v1/alerts?after=7&limit=20")
	if q.after != 7 || q.limit != 20 {
		t.Errorf("alerts got %+v", q)
	}
	ask(q, "GET", "/v1/live?after=1500")
	if q.after != 1500 {
		t.Errorf("live got after=%d", q.after)
	}
}

func TestBadRequestsAreRefused(t *testing.T) {
	for _, target := range []string{
		"/v1/apps",
		"/v1/apps?from=5&to=5",
		"/v1/apps?from=9&to=5",
		"/v1/apps?from=-1&to=5",
		"/v1/apps?from=x&to=5",
		"/v1/apps?from=0&to=99999999999999999",
		"/v1/series?from=0&to=60000",
		"/v1/series?from=0&to=60000&step=59",
		"/v1/series?from=0&to=60000&step=9999999999999",
		"/v1/series?from=0&to=4000000000000&step=60",
		"/v1/series?from=0&to=60000&step=60&app=" + strings.Repeat("a", maxAppID+1),
		"/v1/alerts?limit=0",
		"/v1/alerts?limit=1001",
		"/v1/live?after=now",
	} {
		if w := ask(&fakeQueries{}, "GET", target); w.Code != http.StatusBadRequest || !strings.HasPrefix(w.Body.String(), `{"error":`) {
			t.Errorf("%.80s = %d %s, want 400 with a reason", target, w.Code, w.Body)
		}
	}
}

func TestOnlyReadingIsPossible(t *testing.T) {
	for _, method := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		if w := ask(&fakeQueries{}, method, "/v1/status"); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 405", method, w.Code)
		}
	}
	if w := ask(&fakeQueries{}, "GET", "/v1/other"); w.Code != http.StatusNotFound {
		t.Errorf("unknown path = %d, want 404", w.Code)
	}
}

func TestInternalErrorsStayPrivate(t *testing.T) {
	q := &fakeQueries{fail: errors.New(`open C:\ProgramData\secret.db: denied`)}
	for _, target := range []string{"/v1/apps?from=0&to=1", "/v1/series?from=0&to=1&step=60", "/v1/alerts"} {
		if w := ask(q, "GET", target); w.Code != 500 || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%s = %d %s", target, w.Code, w.Body)
		}
	}
}

func TestNamesCannotBeDisguised(t *testing.T) {
	// Shown as it is, this name reads "invoiceexe.pdf".
	sneaky := traffic.App{ID: "c:\\invoice\u202efdp.exe", Name: "invoice\u202efdp\n", Path: "C:\\invoice\u202efdp.exe"}
	got := toApp(sneaky)
	if got.Name != "invoicefdp" || got.Path != `C:\invoicefdp.exe` {
		t.Errorf("shown as %q, %q", got.Name, got.Path)
	}
	if got.ID != string(sneaky.ID) {
		t.Errorf("ID changed to %q, so its traffic would not be found", got.ID)
	}
	if got := toApp(traffic.App{Name: "\u200b \u202e", Path: `C:\x.exe`}); got.Name != `C:\x.exe` {
		t.Errorf("an invisible name is shown as %q, want the path", got.Name)
	}
}
