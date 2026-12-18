package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"usage_monitor/internal/protocol"
)

var testNow = time.Date(2026, 12, 18, 13, 5, 30, 0, time.UTC)

func testService(t *testing.T, state string) *fakeService {
	t.Helper()
	service, err := newFakeService(state, func() time.Time { return testNow })
	if err != nil {
		t.Fatal(err)
	}
	return service
}

// get reads an answer strictly, so a field the protocol does not have fails.
func get[T any](t *testing.T, service *fakeService, path string) T {
	t.Helper()
	body, err := service.Get(t.Context(), path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var answer T
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&answer); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return answer
}

func TestNormalDataMatchesTheProtocol(t *testing.T) {
	service := testService(t, stateNormal)
	day := fmt.Sprintf("from=%d&to=%d", testNow.Add(-24*time.Hour).UnixMilli(), testNow.UnixMilli())

	if status := get[protocol.Status](t, service, protocol.PathStatus); status.Version != protocol.Version || status.Problem != "" {
		t.Errorf("status = %+v", status)
	}
	live := get[protocol.Live](t, service, protocol.PathLive)
	if len(live.Points) != 300 || len(live.Apps) == 0 {
		t.Errorf("live has %d points and %d apps", len(live.Points), len(live.Apps))
	}
	after := live.Points[297].Time
	if newer := get[protocol.Live](t, service, fmt.Sprintf("%s?after=%d", protocol.PathLive, after)); len(newer.Points) != 3 {
		t.Errorf("after the third last point: %d points, want 3", len(newer.Points))
	}

	apps := get[[]protocol.AppUsage](t, service, protocol.PathApps+"?"+day)
	if len(apps) != len(fakeApps) {
		t.Errorf("%d apps, want %d", len(apps), len(fakeApps))
	}
	all := get[[]protocol.Point](t, service, protocol.PathSeries+"?"+day+"&step=600")
	one := get[[]protocol.Point](t, service, protocol.PathSeries+"?"+day+"&step=600&app=system")
	if len(all) != 144 || len(one) != 144 {
		t.Fatalf("series have %d and %d points, want 144", len(all), len(one))
	}
	if all[100].Received <= one[100].Received || one[100].Received == 0 {
		t.Errorf("all apps moved %d, one app %d", all[100].Received, one[100].Received)
	}

	alerts := get[[]protocol.Alert](t, service, protocol.PathAlerts+"?limit=5")
	if len(alerts) != 5 {
		t.Fatalf("%d alerts, want 5", len(alerts))
	}
	for i := 1; i < len(alerts); i++ {
		if alerts[i].ID >= alerts[i-1].ID || alerts[i].Time > alerts[i-1].Time {
			t.Errorf("alert %d is not older than the one before it", i)
		}
	}
}

func TestStates(t *testing.T) {
	empty := testService(t, stateEmpty)
	if live := get[protocol.Live](t, empty, protocol.PathLive); len(live.Points)+len(live.Apps) != 0 {
		t.Errorf("empty live = %+v", live)
	}
	if problem := get[protocol.Status](t, testService(t, stateProblem), protocol.PathStatus).Problem; problem == "" {
		t.Error("the problem state has no problem")
	}
	if until := get[protocol.Status](t, testService(t, stateLearning), protocol.PathStatus).LearningUntil; until <= testNow.UnixMilli() {
		t.Error("the learning state is not learning")
	}
	if _, err := newFakeService("typo", time.Now); err == nil {
		t.Error("an unknown state was accepted")
	}
	for _, path := range []string{"/v1/series?from=1&to=2&step=1", "/v1/apps", "/v1/nothing"} {
		if _, err := empty.Get(t.Context(), path); err == nil {
			t.Errorf("%s was answered", path)
		}
	}
}

func TestServer(t *testing.T) {
	server := httptest.NewServer(newHandler())
	defer server.Close()

	response, err := http.Get(server.URL + "/?tab=alerts")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if !strings.Contains(string(page), `data-tab="alerts"`) || !strings.Contains(string(page), "previewSend") {
		t.Error("the page is not the preview of the alerts tab")
	}

	for state, want := range map[string]string{
		stateNormal:       `"result":{"version":1`,
		stateNotInstalled: `"code":"not-installed"`,
		stateNotRunning:   `"error":"open the service pipe`,
	} {
		response, err := http.Post(server.URL+"/bridge?state="+state, "application/json", strings.NewReader(`{"id":3,"method":"api","path":"/v1/status"}`))
		if err != nil {
			t.Fatal(err)
		}
		answer, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if !strings.Contains(string(answer), want) {
			t.Errorf("%s: got %s, want %s", state, answer, want)
		}
	}
}

func TestServeRefusesOtherComputers(t *testing.T) {
	if err := serve(t.Context(), "0.0.0.0:0"); err == nil || !strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("serve = %v", err)
	}
}
