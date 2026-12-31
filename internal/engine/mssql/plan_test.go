package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

const testPlanID = "11111111-2222-3333-4444-555555555555"

func testPlan() engine.Plan {
	set := engine.DatabaseSet{Mode: engine.SetSystem}
	return engine.Plan{ID: testPlanID, Name: "godbm test plan", Subplans: []engine.Subplan{{
		Name: "Nightly", Enabled: true, GoOn: true,
		Schedule: engine.Schedule{Kind: engine.ScheduleWeekly, Every: 1, Days: []int{1, 3}, Time: "02:30"},
		Steps:    []engine.Task{{Kind: engine.TaskCheckDB, Databases: set}, {Kind: engine.TaskCheckDB, Databases: set}},
	}}}
}

func TestStepHead(t *testing.T) {
	steps, err := planSteps(testPlan(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 3 {
		t.Fatalf("%d steps, want 2 and the result", len(steps))
	}
	for i, st := range steps {
		x, changed := readStep(strings.ReplaceAll(st.command, "\n", "\r\n"))
		if x == nil || changed || x.Subplan != "Nightly" || (x.Task == nil) != (i == 2) {
			t.Errorf("step %d: %+v changed %v", i, x, changed)
		}
	}
	if x, changed := readStep(steps[0].command + "\nDROP DATABASE x"); x == nil || !changed {
		t.Error("a change by hand was not seen")
	}
	if x, _ := readStep("BACKUP DATABASE x"); x != nil {
		t.Error("a step from elsewhere has a head")
	}
}

func TestSQLStep(t *testing.T) {
	for text, ok := range map[string]bool{"SELECT 1": true, "SELECT 1\nGO\nSELECT 2": false, "SELECT 1\r\n go 5\r\n": false, "EXEC p -- GO": true, " \n": false} {
		_, err := taskScript(engine.Task{Kind: engine.TaskSQL, SQL: &engine.SQLOptions{Name: "x", Database: "master", Text: text}})
		if (err == nil) != ok {
			t.Errorf("%q: %v", text, err)
		}
	}
	if _, err := taskScript(engine.Task{Kind: engine.TaskSQL}); err == nil {
		t.Error("no options, no error")
	}
}

func TestScheduleArgs(t *testing.T) {
	for _, c := range []struct {
		x    engine.Schedule
		want string // "" is refused
	}{
		{engine.Schedule{Kind: engine.ScheduleDaily, Every: 2, Time: "00:05"}, "@freq_type = 4, @freq_interval = 2, @freq_subday_type = 1"},
		{engine.Schedule{Kind: engine.ScheduleDaily, Every: 1, Time: "06:00", Repeat: 15, Until: "22:00"}, "@freq_subday_type = 4, @freq_subday_interval = 15, @active_start_time = 60000, @active_end_time = 220000"},
		{engine.Schedule{Kind: engine.ScheduleWeekly, Every: 1, Days: []int{0, 6}, Time: "23:59"}, "@freq_type = 8, @freq_interval = 65, @freq_recurrence_factor = 1"},
		{engine.Schedule{Kind: engine.ScheduleMonthly, Every: 1, Time: "01:00"}, "@freq_type = 32, @freq_interval = 8, @freq_relative_interval = 16"},
		{engine.Schedule{Kind: engine.ScheduleWeekly, Every: 1, Time: "01:00"}, ""},
		{engine.Schedule{Kind: engine.ScheduleMonthly, Every: 1, Day: 31, Time: "01:00"}, ""},
		{engine.Schedule{Kind: engine.ScheduleDaily, Every: 1, Time: "24:00"}, ""},
		{engine.Schedule{Kind: engine.ScheduleDaily, Every: 0, Time: "01:00"}, ""},
		{engine.Schedule{Kind: engine.ScheduleDaily, Every: 1, Time: "10:00", Repeat: 60, Until: "09:00"}, ""},
		{engine.Schedule{Kind: engine.ScheduleDaily, Every: 1, Time: "10:00", Repeat: 90}, ""},
	} {
		got, err := scheduleArgs(c.x)
		if (err != nil) != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q, %v", c.x, got, err)
		}
	}
}

func TestReadSchedule(t *testing.T) {
	ok := agentSchedule{kind: 8, interval: 10, subType: 1, factor: 1, start: 23000, end: 235959, plain: true}
	if x := readSchedule([]agentSchedule{ok}); !sameSchedule(x, testPlan().Subplans[0].Schedule) {
		t.Errorf("%+v", x)
	}
	odd := ok
	odd.plain = false
	secs := ok
	secs.start = 23015
	for _, l := range [][]agentSchedule{{ok, ok}, {odd}, {secs}, {{kind: 64, plain: true}}} {
		if x := readSchedule(l); x.Kind != engine.ScheduleCustom {
			t.Errorf("%+v: %+v", l, x)
		}
	}
	if x := readSchedule(nil); x.Kind != engine.ScheduleManual {
		t.Errorf("%+v", x)
	}
}

func TestPlanScriptRefuses(t *testing.T) {
	for name, change := range map[string]func(*engine.Plan){
		"no name":       func(p *engine.Plan) { p.Name = " " },
		"line in name":  func(p *engine.Plan) { p.Name = "a\nDROP" },
		"no subplans":   func(p *engine.Plan) { p.Subplans = nil },
		"no steps":      func(p *engine.Plan) { p.Subplans[0].Steps = nil },
		"same names":    func(p *engine.Plan) { p.Subplans = append(p.Subplans, p.Subplans[0]) },
		"bad id":        func(p *engine.Plan) { p.ID = "x" },
		"job gone":      func(p *engine.Plan) { p.Subplans[0].JobID = testPlanID },
		"plan gone":     func(p *engine.Plan) { p.Rev = "1" },
		"token":         func(p *engine.Plan) { p.Subplans[0].Name = "$(X)" },
		"custom choice": func(p *engine.Plan) { p.Subplans[0].Schedule.Kind = engine.ScheduleCustom },
	} {
		p := testPlan()
		change(&p)
		if s, err := planScript(p, nil); err == nil {
			t.Errorf("%s: no error\n%s", name, s)
		}
	}
	if _, err := planScript(testPlan(), nil); err != nil {
		t.Error(err)
	}
}
