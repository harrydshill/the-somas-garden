package agenttest

import (
	"bytes"
	"strings"
	"testing"

	"selforg-garden/pkg/society"
)

func TestReportRecordsEveryDayAndRenders(t *testing.T) {
	settings := society.DefaultSettings()
	settings.Days, settings.Months, settings.Copies = 4, 2, 2
	teams := []society.Team{{Name: "Tested", Policy: "warden", Copies: 2}, {Name: "Locusts", Policy: "locust", Copies: 2}}
	world, err := society.New(settings, teams, 7)
	if err != nil {
		t.Fatal(err)
	}
	rec := newDayRecorder(world, t.TempDir())
	for !world.Done {
		if err := world.Step(); err != nil {
			t.Fatal(err)
		}
		rec.observe(world)
	}
	if rec.err != nil {
		t.Fatalf("turn log: %v", rec.err)
	}
	if got, want := len(rec.days), settings.Days*settings.Months; got != want {
		t.Fatalf("recorded %d days, want %d", got, want)
	}
	cfg := Config{AgentName: "Tested", Seeds: 1, FirstSeed: 7, Settings: settings}
	data := newReportData(cfg, teams)
	data.addScenario(scenario{}, nil)
	data.addWorld(7, rec, worldResults(world), 0)
	w := data.Scenarios[0].Worlds[0]
	if w.Months[0] != 1 || w.Months[len(w.Months)-1] != 2 {
		t.Fatalf("months = %v", w.Months)
	}
	var page bytes.Buffer
	if err := writeReport(&page, data); err != nil {
		t.Fatal(err)
	}
	html := page.String()
	for _, want := range []string{`"agent":"Tested"`, `"policy":"challenger"`, "data:image/webp;base64,"} {
		if !strings.Contains(html, want) {
			t.Errorf("report is missing %s", want)
		}
	}
	if strings.Contains(html, "/*REPORT_DATA*/") || strings.Contains(html, "/*REPORT_IMAGES*/") {
		t.Error("report still contains template markers")
	}
}

func TestReportPath(t *testing.T) {
	if got := reportPath("out/results.csv"); got != "out/results-report.html" {
		t.Fatalf("reportPath = %q", got)
	}
}
