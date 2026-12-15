package datadog

import (
	"bytes"
	"strings"
	"testing"
)

func TestRenderDashboardsOutputs(t *testing.T) {
	r, err := RenderDashboards(dashboardFixtures(t)["edge-cases"], Options{})
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(r.DashboardsTF, `output "dashboards"`); n != 1 {
		t.Fatalf("output dashboards = %d", n)
	}
	for _, res := range r.Resources {
		for _, want := range []string{
			`"` + res + `" = {`,
			"datadog_dashboard_json." + res + ".id",
			"datadog_dashboard_json." + res + ".url",
		} {
			if !strings.Contains(r.DashboardsTF, want) {
				t.Errorf("dashboards.tf lacks %q", want)
			}
		}
	}
	if !strings.Contains(r.DashboardsTF, `nr_key = "NR-EDGE-1#NR-EDGE-1-p1"`) {
		t.Error("output lacks the New Relic key")
	}
	if !strings.Contains(r.DashboardsTF, `output "dashboard_urls"`) {
		t.Error("the dashboard_urls output (read by compare) must stay")
	}
}

func TestParseDashboardOutputs(t *testing.T) {
	js := `{
  "dashboard_urls": {"value": {"a#b": "/dashboard/x"}},
  "dashboards": {"sensitive": false, "type": "dynamic", "value": {
    "z_page": {"id": "zzz", "url": "https://app.datadoghq.eu/dashboard/zzz/t", "title": "Zed", "nr_key": "G#Z"},
    "m_page": {"id": "mmm", "url": "", "title": "Em", "nr_key": "G#M"},
    "a_page": {"id": "aaa", "url": "/dashboard/aaa/first", "title": "Ay", "nr_key": "G#A"}
  }}
}`
	got, err := ParseDashboardOutputs([]byte(js), "https://app.datadoghq.com/")
	if err != nil {
		t.Fatal(err)
	}
	want := []Published{
		{Title: "Ay", ID: "aaa", URL: "https://app.datadoghq.com/dashboard/aaa/first", Key: "a_page", NRKey: "G#A"},
		{Title: "Em", ID: "mmm", URL: "https://app.datadoghq.com/dashboard/mmm", Key: "m_page", NRKey: "G#M"},
		{Title: "Zed", ID: "zzz", URL: "https://app.datadoghq.eu/dashboard/zzz/t", Key: "z_page", NRKey: "G#Z"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestParseDashboardOutputsEdgeCases(t *testing.T) {
	for _, js := range []string{`{}`, `{"dashboards": {"value": null}}`, `{"dashboards": {"value": {}}}`} {
		if got, err := ParseDashboardOutputs([]byte(js), "https://x"); err != nil || len(got) != 0 {
			t.Errorf("%s: got %v, %v", js, got, err)
		}
	}
	for _, js := range []string{`not json`, `{"dashboards": {"value": [1]}}`, `{"dashboards": {"value": {"k": {"url": "/d"}}}}`} {
		if _, err := ParseDashboardOutputs([]byte(js), "https://x"); err == nil {
			t.Errorf("%s: want an error", js)
		}
	}
}

func TestSiteHelpers(t *testing.T) {
	tests := []struct{ in, site, api, app string }{
		{"", "datadoghq.com", "https://api.datadoghq.com/", "https://app.datadoghq.com"},
		{"datadoghq.eu", "datadoghq.eu", "https://api.datadoghq.eu/", "https://app.datadoghq.eu"},
		{"https://api.datadoghq.eu/", "datadoghq.eu", "https://api.datadoghq.eu/", "https://app.datadoghq.eu"},
		{"app.datadoghq.com", "datadoghq.com", "https://api.datadoghq.com/", "https://app.datadoghq.com"},
		{"US3.datadoghq.com", "us3.datadoghq.com", "https://api.us3.datadoghq.com/", "https://us3.datadoghq.com"},
		{"ap1.datadoghq.com", "ap1.datadoghq.com", "https://api.ap1.datadoghq.com/", "https://ap1.datadoghq.com"},
		{"ddog-gov.com", "ddog-gov.com", "https://api.ddog-gov.com/", "https://app.ddog-gov.com"},
	}
	for _, tc := range tests {
		site, err := NormalizeSite(tc.in)
		if err != nil || site != tc.site || APIURL(site) != tc.api || AppURL(site) != tc.app {
			t.Errorf("%q -> %q %q %q (%v)", tc.in, site, APIURL(site), AppURL(site), err)
		}
	}
	for _, bad := range []string{"datadoghq", "a b.com", "evil.com/x", "x.com:80", "user@x.com", "-a.com"} {
		if _, err := NormalizeSite(bad); err == nil {
			t.Errorf("NormalizeSite(%q) should fail", bad)
		}
	}
}

func TestRedactWriterMasksAcrossWrites(t *testing.T) {
	var dst bytes.Buffer
	w := NewRedactWriter(&dst, "***", "SECRETKEY123", "", "SECRET")
	for _, chunk := range []string{"a SECRET", "KEY123 b\nSECRET twice SECRETKEY123\nno newline SEC", "RET"} {
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if dst.String() != "a *** b\n*** twice ***\n" {
		t.Errorf("before flush: %q", dst.String())
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if got := dst.String(); strings.Contains(got, "SEC") || !strings.HasSuffix(got, "no newline ***") {
		t.Errorf("after flush: %q", got)
	}
}

func TestPlanSummary(t *testing.T) {
	if got := PlanSummary("blah\n\nPlan: 1 to add, 0 to change, 0 to destroy.\n"); got != "Plan: 1 to add, 0 to change, 0 to destroy." {
		t.Errorf("got %q", got)
	}
	if got := PlanSummary("│ x\nNo changes. Your infrastructure matches the configuration.\n"); !strings.HasPrefix(got, "No changes.") {
		t.Errorf("got %q", got)
	}
	if PlanSummary("nothing") != "" {
		t.Error("want empty")
	}
}
