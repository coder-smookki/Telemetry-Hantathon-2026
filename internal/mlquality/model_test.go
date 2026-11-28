package mlquality

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadTestModel(t testing.TB) *Model {
	t.Helper()
	m, err := LoadFile("testdata/model_test.json")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTestModelMatchesCatBoost(t *testing.T) {
	m := loadTestModel(t)
	if m.Trees() != 48 || m.Manifest().ModelID != "go-test-seed7" {
		t.Fatalf("unexpected model: %d trees, id %q", m.Trees(), m.Manifest().ModelID)
	}
	maxRaw, maxProb, maxGoFeat := 0.0, 0.0, 0.0
	for _, trip := range loadFixture(t) {
		rows, err := Features(trip.points(), trip.route(t))
		if err != nil {
			t.Fatal(err)
		}
		for i := range trip.Prob {
			py := trip.pythonRow(i)
			maxRaw = math.Max(maxRaw, math.Abs(m.Raw(&py)-float64(trip.Raw[i])))
			maxProb = math.Max(maxProb, math.Abs(m.Probability(&py)-float64(trip.Prob[i])))
			maxGoFeat = math.Max(maxGoFeat, math.Abs(m.Probability(&rows[i])-float64(trip.Prob[i])))
		}
	}
	t.Logf("max |raw - catboost| %.3g, max |p - catboost| %.3g (Python features), %.3g (Go features)", maxRaw, maxProb, maxGoFeat)
	if maxRaw > 1e-12 || maxProb > 1e-12 || maxGoFeat > 1e-12 {
		t.Fatalf("parity with CatBoost broken: raw %g, prob %g, prob on Go features %g", maxRaw, maxProb, maxGoFeat)
	}
}

func tinyManifest() Manifest {
	return Manifest{Format: "catboost-json", FeatureVersion: FeatureVersion, FeatureNames: FeatureNames[:]}
}

const tinyModel = `{
  "features_info": {"float_features": [
    {"feature_index": 0, "flat_feature_index": 0, "borders": [0.5], "has_nans": true, "nan_value_treatment": "AsFalse"},
    {"feature_index": 1, "flat_feature_index": 1, "borders": [1.5, 2.5], "has_nans": true, "nan_value_treatment": "AsTrue"}
  ]},
  "oblivious_trees": [
    {"leaf_values": [0, 1, 2, 3], "splits": [
      {"border": 0.5, "float_feature_index": 0, "split_index": 0, "split_type": "FloatFeature"},
      {"border": 1.5, "float_feature_index": 1, "split_index": 1, "split_type": "FloatFeature"}]},
    {"leaf_values": [0, 10], "splits": [
      {"border": 2.5, "float_feature_index": 1, "split_index": 2, "split_type": "FloatFeature"}]}
  ],
  "scale_and_bias": [2, [0.25]]
}`

func TestLeafIndexBitOrderAndNaN(t *testing.T) {
	m, err := Load(strings.NewReader(tinyModel), tinyManifest())
	if err != nil {
		t.Fatal(err)
	}
	nan := float32(math.NaN())
	cases := []struct {
		f0, f1 float32
		want   float64
	}{
		{0, 0, 0.25},
		{1, 0, 2*1 + 0.25},
		{0, 2, 2*2 + 0.25},
		{1, 2, 2*3 + 0.25},
		{0.5, 1.5, 0.25},
		{1, 3, 2*(3+10) + 0.25},
		{nan, 0, 0.25},
		{0, nan, 2*(2+10) + 0.25},
	}
	for _, c := range cases {
		var row Row
		row[0], row[1] = c.f0, c.f1
		if got := m.Raw(&row); got != c.want {
			t.Errorf("Raw(%v, %v) = %v, want %v", c.f0, c.f1, got, c.want)
		}
	}
	var row Row
	if got, want := m.Probability(&row), 1/(1+math.Exp(-0.25)); got != want {
		t.Errorf("Probability = %v, want %v", got, want)
	}
}

func TestLoadRejectsUnsupportedModels(t *testing.T) {
	replace := func(old, new string) string { return strings.Replace(tinyModel, old, new, 1) }
	cases := map[string]string{
		"categorical feature": replace(`"float_features": [`, `"categorical_features": [{"feature_index": 0}], "float_features": [`),
		"unknown border":      replace(`{"border": 1.5, "float_feature_index": 1`, `{"border": 1.75, "float_feature_index": 1`),
		"leaf count":          replace(`"leaf_values": [0, 10]`, `"leaf_values": [0, 10, 20]`),
		"split type":          replace(`"split_type": "FloatFeature"}]}`, `"split_type": "OnlineCtr"}]}`),
		"nan treatment":       replace(`"nan_value_treatment": "AsTrue"`, `"nan_value_treatment": "Sometimes"`),
		"feature index":       replace(`"feature_index": 1, "flat_feature_index": 1`, `"feature_index": 40, "flat_feature_index": 40`),
		"bias dimensions":     replace(`[2, [0.25]]`, `[2, [0.25, 1]]`),
		"non symmetric trees": replace(`"scale_and_bias"`, `"trees": [{}], "scale_and_bias"`),
	}
	for name, doc := range cases {
		if _, err := Load(strings.NewReader(doc), tinyManifest()); !errors.Is(err, ErrModel) {
			t.Errorf("%s: err = %v, want ErrModel", name, err)
		}
	}
	bad := tinyManifest()
	bad.FeatureVersion = "fA-v0"
	if _, err := Load(strings.NewReader(tinyModel), bad); !errors.Is(err, ErrModel) {
		t.Errorf("feature version: err = %v", err)
	}
	bad = tinyManifest()
	bad.FeatureNames = append([]string(nil), FeatureNames[:]...)
	bad.FeatureNames[3] = "d_anchor_m"
	if _, err := Load(strings.NewReader(tinyModel), bad); !errors.Is(err, ErrModel) {
		t.Errorf("feature names: err = %v", err)
	}
	bad = tinyManifest()
	bad.Trees = 5
	if _, err := Load(strings.NewReader(tinyModel), bad); !errors.Is(err, ErrModel) {
		t.Errorf("tree count: err = %v", err)
	}
}

func TestLoadFileChecksManifestChecksum(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.json")
	if err := os.WriteFile(path, []byte(tinyModel), 0o600); err != nil {
		t.Fatal(err)
	}
	man := tinyManifest()
	sum := sha256.Sum256([]byte(tinyModel))
	man.ModelJSONSHA256 = hex.EncodeToString(sum[:])
	write := func(m Manifest) {
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "m.manifest.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(man)
	if _, err := LoadFile(path); err != nil {
		t.Fatalf("valid model: %v", err)
	}
	man.ModelJSONSHA256 = strings.Repeat("0", 64)
	write(man)
	if _, err := LoadFile(path); !errors.Is(err, ErrModel) {
		t.Fatalf("checksum mismatch: err = %v", err)
	}
	if _, err := LoadFile(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing file must fail")
	}
}
