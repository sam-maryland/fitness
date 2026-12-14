package applehealth

import (
	"strings"
	"testing"
	"time"

	"github.com/sam-maryland/fitness/internal/model"
)

const sample = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE HealthData [
<!ELEMENT HealthData (ExportDate,Me,(Record|Workout)*)>
]>
<HealthData locale="en_US">
 <ExportDate value="2026-12-14 08:00:00 -0500"/>
 <Record type="HKQuantityTypeIdentifierHeartRate" sourceName="Watch" unit="count/min" startDate="2026-12-13 07:00:00 -0500" endDate="2026-12-13 07:00:00 -0500" value="61"/>
 <Record type="HKQuantityTypeIdentifierRestingHeartRate" sourceName="Watch" unit="count/min" startDate="2026-12-13 00:01:00 -0500" endDate="2026-12-13 23:59:00 -0500" value="54"/>
 <Record type="HKQuantityTypeIdentifierHeartRateVariabilitySDNN" sourceName="Watch" unit="ms" startDate="2026-12-13 03:00:00 -0500" endDate="2026-12-13 03:01:00 -0500" value="40">
  <HeartRateVariabilityMetadataList>
  </HeartRateVariabilityMetadataList>
 </Record>
 <Record type="HKQuantityTypeIdentifierHeartRateVariabilitySDNN" sourceName="Watch" unit="ms" startDate="2026-12-13 15:00:00 -0500" endDate="2026-12-13 15:01:00 -0500" value="50"/>
 <Record type="HKQuantityTypeIdentifierStepCount" sourceName="iPhone" unit="count" startDate="2026-12-13 09:00:00 -0500" endDate="2026-12-13 10:00:00 -0500" value="3000"/>
 <Record type="HKQuantityTypeIdentifierStepCount" sourceName="iPhone" unit="count" startDate="2026-12-13 11:00:00 -0500" endDate="2026-12-13 12:00:00 -0500" value="2000"/>
 <Record type="HKQuantityTypeIdentifierStepCount" sourceName="Watch" unit="count" startDate="2026-12-13 09:00:00 -0500" endDate="2026-12-13 12:00:00 -0500" value="5600"/>
 <Record type="HKQuantityTypeIdentifierBodyMass" sourceName="Scale" unit="lb" startDate="2026-12-13 06:30:00 -0500" endDate="2026-12-13 06:30:00 -0500" value="180"/>
 <Record type="HKQuantityTypeIdentifierAppleSleepingWristTemperature" sourceName="Watch" unit="degF" startDate="2026-12-12 23:00:00 -0500" endDate="2026-12-13 06:00:00 -0500" value="95.9"/>
 <Record type="HKCategoryTypeIdentifierSleepAnalysis" sourceName="Watch" startDate="2026-12-12 23:00:00 -0500" endDate="2026-12-13 01:00:00 -0500" value="HKCategoryValueSleepAnalysisAsleepCore"/>
 <Record type="HKCategoryTypeIdentifierSleepAnalysis" sourceName="Watch" startDate="2026-12-13 01:00:00 -0500" endDate="2026-12-13 02:00:00 -0500" value="HKCategoryValueSleepAnalysisAsleepDeep"/>
 <Record type="HKCategoryTypeIdentifierSleepAnalysis" sourceName="Watch" startDate="2026-12-13 02:00:00 -0500" endDate="2026-12-13 02:10:00 -0500" value="HKCategoryValueSleepAnalysisAwake"/>
 <Record type="HKCategoryTypeIdentifierSleepAnalysis" sourceName="Watch" startDate="2026-12-13 02:10:00 -0500" endDate="2026-12-13 06:10:00 -0500" value="HKCategoryValueSleepAnalysisAsleepREM"/>
 <Record type="HKCategoryTypeIdentifierSleepAnalysis" sourceName="iPhone" startDate="2026-12-12 22:30:00 -0500" endDate="2026-12-13 06:30:00 -0500" value="HKCategoryValueSleepAnalysisInBed"/>
 <Record type="HKCategoryTypeIdentifierSleepAnalysis" sourceName="iPhone" startDate="2026-12-12 23:00:00 -0500" endDate="2026-12-13 06:30:00 -0500" value="HKCategoryValueSleepAnalysisAsleepUnspecified"/>
 <Workout workoutActivityType="HKWorkoutActivityTypeCycling" duration="45" durationUnit="min" sourceName="Peloton" startDate="2026-12-13 17:00:00 -0500" endDate="2026-12-13 17:45:30 -0500">
  <MetadataEntry key="HKIndoorWorkout" value="1"/>
  <WorkoutStatistics type="HKQuantityTypeIdentifierHeartRate" startDate="2026-12-13 17:00:00 -0500" endDate="2026-12-13 17:45:30 -0500" average="132.4" minimum="90" maximum="158" unit="count/min"/>
  <WorkoutStatistics type="HKQuantityTypeIdentifierActiveEnergyBurned" startDate="2026-12-13 17:00:00 -0500" endDate="2026-12-13 17:45:30 -0500" sum="410" unit="Cal"/>
  <WorkoutStatistics type="HKQuantityTypeIdentifierDistanceCycling" startDate="2026-12-13 17:00:00 -0500" endDate="2026-12-13 17:45:30 -0500" sum="13.2" unit="mi"/>
 </Workout>
 <Workout workoutActivityType="HKWorkoutActivityTypeRunning" duration="30.5" durationUnit="min" totalDistance="5.1" totalDistanceUnit="km" totalEnergyBurned="320" totalEnergyBurnedUnit="kcal" sourceName="Apple Watch" startDate="2026-12-12 07:00:00 -0500" endDate="2026-12-12 07:31:00 -0500">
 </Workout>
 <Workout workoutActivityType="HKWorkoutActivityTypeTraditionalStrengthTraining" duration="40" durationUnit="min" sourceName="Peloton" startDate="2025-01-01 07:00:00 -0500" endDate="2025-01-01 07:40:00 -0500"/>
</HealthData>
`

func TestImport(t *testing.T) {
	loc, _ := time.LoadLocation("America/New_York")
	b, st, err := Import(strings.NewReader(sample), Options{Loc: loc, Since: time.Date(2026, 1, 1, 0, 0, 0, 0, loc)})
	if err != nil {
		t.Fatal(err)
	}
	if st.Workouts != 2 {
		t.Fatalf("want 2 workouts after --since, got %d", st.Workouts)
	}
	byType := map[string]model.Workout{}
	for _, w := range b.Workouts {
		byType[w.Type] = w
	}
	ride, run := byType[model.TypeCycling], byType[model.TypeRunning]
	if ride.Type != model.TypeCycling || ride.DurationSec != 2700 || *ride.AvgHR != 132.4 || *ride.MaxHR != 158 {
		t.Errorf("ride parsed wrong: %+v", ride)
	}
	if d := *ride.DistanceM; d < 21240 || d > 21250 {
		t.Errorf("ride distance %v, want ~21243 m (13.2 mi)", d)
	}
	if ride.Indoor == nil || !*ride.Indoor || *ride.EnergyKcal != 410 {
		t.Errorf("ride indoor/energy wrong: %+v", ride)
	}
	if *run.DistanceM != 5100 || *run.EnergyKcal != 320 || run.DurationSec != 1830 {
		t.Errorf("legacy-attribute run parsed wrong: %+v", run)
	}
	if ride.ID == "" || ride.ID == run.ID {
		t.Error("workout IDs must be set and distinct")
	}

	got := map[string]float64{}
	for _, m := range b.Metrics {
		got[m.Date+"/"+m.Metric] = m.Value
	}
	checks := map[string]float64{
		"2026-12-13/resting_hr": 54,
		"2026-12-13/hrv_sdnn":   45,   // mean of 40 and 50 (multi-line record included)
		"2026-12-13/steps":      5600, // max(iPhone 5000, Watch 5600), not 10600
		"2026-12-13/body_mass":  81.65,
		"2026-12-13/wrist_temp": 35.5, // 95.9 F, dated to wake day
	}
	for k, want := range checks {
		if v, ok := got[k]; !ok || v != want {
			t.Errorf("%s = %v (present %v), want %v", k, v, ok, want)
		}
	}
	if _, ok := got["2026-12-13/heart_rate"]; ok {
		t.Error("raw heart rate samples should be skipped")
	}

	if len(b.Sleep) != 1 {
		t.Fatalf("want 1 night, got %d: %+v", len(b.Sleep), b.Sleep)
	}
	n := b.Sleep[0]
	// Watch has stages, so it beats the iPhone's longer unstaged estimate.
	if n.Date != "2026-12-13" || n.AsleepSec != 7*3600 || n.DeepSec != 3600 || n.REMSec != 4*3600 || n.AwakeSec != 600 {
		t.Errorf("sleep night wrong: %+v", n)
	}

	clean, rej := model.Validate(b, time.Date(2026, 12, 14, 9, 0, 0, 0, loc))
	if len(rej) != 0 {
		t.Errorf("importer output should validate cleanly, got %+v", rej)
	}
	if len(clean.Workouts) != 2 {
		t.Error("validated workouts lost")
	}
}

func TestReimportStableIDs(t *testing.T) {
	a, _, _ := Import(strings.NewReader(sample), Options{Loc: time.UTC})
	b, _, _ := Import(strings.NewReader(sample), Options{Loc: time.UTC})
	ids := map[string]bool{}
	for _, w := range a.Workouts {
		ids[w.ID] = true
	}
	for _, w := range b.Workouts {
		if !ids[w.ID] {
			t.Fatalf("ID %s changed between imports", w.ID)
		}
	}
}
