package mlquality

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
)

// EnvModelPath - переменная окружения с путём к JSON-файлу полной модели A
// (файл хранится вне git: он больше предела релиза 5 МБ).
const EnvModelPath = "TRANSITLAB_MLQ_MODEL"

// maxDepth - наибольшая поддерживаемая глубина симметричного дерева.
const maxDepth = 16

// ErrModel возвращается при разборе модели, которую оценщик не
// поддерживает или которая не согласована с манифестом.
var ErrModel = errors.New("mlquality: unsupported or inconsistent model")

// Manifest - описание модели рядом с её JSON-файлом: версия и имена
// признаков, идентификатор запуска, пороги рабочих точек, контрольная
// сумма JSON-файла и признак рекомендательного использования.
type Manifest struct {
	Format          string             `json:"format"`
	ModelID         string             `json:"model_id"`
	FeatureVersion  string             `json:"feature_version"`
	FeatureNames    []string           `json:"feature_names"`
	Trees           int                `json:"trees"`
	OperatingPoints map[string]float64 `json:"operating_points"`
	ModelJSONFile   string             `json:"model_json_file"`
	ModelJSONSHA256 string             `json:"model_json_sha256"`
	TrainedOn       string             `json:"trained_on"`
	AdvisoryOnly    bool               `json:"advisory_only"`
}

// floatFeature - используемый моделью числовой признак: столбец строки,
// возрастающие границы float32 и замена NaN (+Inf для AsTrue, иначе -Inf).
type floatFeature struct {
	column    int
	borders   []float32
	nanAsTrue bool
}

// Model - симметричные деревья CatBoost (oblivious trees) для бинарной
// классификации по признакам Row. Условие разбиения - значение признака
// строго больше границы; разбиение с номером d в списке дерева даёт бит d
// индекса листа. Сумма листьев идёт в порядке деревьев в float64, затем
// применяются масштаб и сдвиг; вероятность - сигмоида суммы.
type Model struct {
	manifest   Manifest
	features   []floatFeature
	treeDepth  []uint8
	splits     []split
	leaves     []float64
	leafOffset []int32
	scale      float64
	bias       float64
}

// split - разбиение дерева: номер используемого признака и номер интервала,
// начиная с которого условие истинно (номер границы плюс один).
type split struct {
	feat uint16
	bin  int32
}

// jsonFloatFeature - описание числового признака в JSON-модели CatBoost.
type jsonFloatFeature struct {
	FlatFeatureIndex  int       `json:"flat_feature_index"`
	FeatureIndex      int       `json:"feature_index"`
	Borders           []float64 `json:"borders"`
	HasNans           bool      `json:"has_nans"`
	NanValueTreatment string    `json:"nan_value_treatment"`
}

// jsonSplit - разбиение симметричного дерева в JSON-модели CatBoost.
type jsonSplit struct {
	Border            float64 `json:"border"`
	FloatFeatureIndex int     `json:"float_feature_index"`
	SplitIndex        int     `json:"split_index"`
	SplitType         string  `json:"split_type"`
}

// jsonModel - разбираемая часть JSON-модели CatBoost; блок model_info не
// нужен оценщику и не читается.
type jsonModel struct {
	FeaturesInfo struct {
		FloatFeatures       []jsonFloatFeature `json:"float_features"`
		CategoricalFeatures []json.RawMessage  `json:"categorical_features"`
		TextFeatures        []json.RawMessage  `json:"text_features"`
		EmbeddingFeatures   []json.RawMessage  `json:"embedding_features"`
	} `json:"features_info"`
	ObliviousTrees []struct {
		LeafValues []float64   `json:"leaf_values"`
		Splits     []jsonSplit `json:"splits"`
	} `json:"oblivious_trees"`
	Trees        json.RawMessage `json:"trees"`
	ScaleAndBias []any           `json:"scale_and_bias"`
}

// LoadFile загружает модель из JSON-файла CatBoost path и манифест рядом с
// ним (имя файла без .json плюс .manifest.json). Проверяет контрольную
// сумму JSON-файла, версию и имена признаков и число деревьев; ошибка
// ErrModel - при несогласованности или неподдерживаемой модели.
func LoadFile(path string) (*Model, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("mlquality: read model: %w", err)
	}
	manPath := strings.TrimSuffix(path, ".json") + ".manifest.json"
	manData, err := os.ReadFile(manPath)
	if err != nil {
		return nil, fmt.Errorf("mlquality: read manifest: %w", err)
	}
	var man Manifest
	if err := json.Unmarshal(manData, &man); err != nil {
		return nil, fmt.Errorf("%w: manifest: %v", ErrModel, err)
	}
	sum := sha256.Sum256(data)
	if man.ModelJSONSHA256 != "" && man.ModelJSONSHA256 != hex.EncodeToString(sum[:]) {
		return nil, fmt.Errorf("%w: sha256 of %s does not match the manifest", ErrModel, path)
	}
	return Load(bytes.NewReader(data), man)
}

// Load разбирает JSON-модель CatBoost из r и проверяет её по манифесту man:
// формат catboost-json, версия признаков FeatureVersion, имена признаков
// FeatureNames, число деревьев (если указано), только числовые признаки и
// симметричные деревья, листья бинарной классификации.
func Load(r io.Reader, man Manifest) (*Model, error) {
	if man.Format != "catboost-json" {
		return nil, fmt.Errorf("%w: manifest format %q", ErrModel, man.Format)
	}
	if man.FeatureVersion != FeatureVersion {
		return nil, fmt.Errorf("%w: feature version %q, want %q", ErrModel, man.FeatureVersion, FeatureVersion)
	}
	if len(man.FeatureNames) != NumFeatures {
		return nil, fmt.Errorf("%w: %d feature names, want %d", ErrModel, len(man.FeatureNames), NumFeatures)
	}
	for i, name := range man.FeatureNames {
		if name != FeatureNames[i] {
			return nil, fmt.Errorf("%w: feature %d is %q, want %q", ErrModel, i, name, FeatureNames[i])
		}
	}
	var jm jsonModel
	dec := json.NewDecoder(r)
	if err := dec.Decode(&jm); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrModel, err)
	}
	m, err := build(jm)
	if err != nil {
		return nil, err
	}
	if man.Trees != 0 && man.Trees != len(m.treeDepth) {
		return nil, fmt.Errorf("%w: %d trees, manifest says %d", ErrModel, len(m.treeDepth), man.Trees)
	}
	m.manifest = man
	return m, nil
}

// build переводит разобранный JSON в плоские массивы оценщика.
func build(jm jsonModel) (*Model, error) {
	fi := jm.FeaturesInfo
	if len(fi.CategoricalFeatures) > 0 || len(fi.TextFeatures) > 0 || len(fi.EmbeddingFeatures) > 0 {
		return nil, fmt.Errorf("%w: only float features are supported", ErrModel)
	}
	if len(jm.Trees) > 0 && string(jm.Trees) != "null" {
		return nil, fmt.Errorf("%w: only oblivious trees are supported", ErrModel)
	}
	if len(jm.ObliviousTrees) == 0 {
		return nil, fmt.Errorf("%w: no trees", ErrModel)
	}
	m := &Model{scale: 1}
	byIndex := map[int]int{}
	for _, f := range fi.FloatFeatures {
		if f.FlatFeatureIndex < 0 || f.FlatFeatureIndex >= NumFeatures || f.FeatureIndex != f.FlatFeatureIndex {
			return nil, fmt.Errorf("%w: float feature index %d/%d", ErrModel, f.FeatureIndex, f.FlatFeatureIndex)
		}
		if _, dup := byIndex[f.FeatureIndex]; dup {
			return nil, fmt.Errorf("%w: duplicate float feature %d", ErrModel, f.FeatureIndex)
		}
		ff := floatFeature{column: f.FlatFeatureIndex, borders: make([]float32, len(f.Borders))}
		switch f.NanValueTreatment {
		case "AsIs", "AsFalse", "":
		case "AsTrue":
			ff.nanAsTrue = true
		default:
			return nil, fmt.Errorf("%w: nan_value_treatment %q", ErrModel, f.NanValueTreatment)
		}
		for k, b := range f.Borders {
			ff.borders[k] = float32(b)
			if k > 0 && !(ff.borders[k] > ff.borders[k-1]) {
				return nil, fmt.Errorf("%w: borders of feature %d are not increasing", ErrModel, f.FeatureIndex)
			}
		}
		byIndex[f.FeatureIndex] = len(m.features)
		m.features = append(m.features, ff)
	}
	for t, tree := range jm.ObliviousTrees {
		depth := len(tree.Splits)
		if depth > maxDepth {
			return nil, fmt.Errorf("%w: tree %d depth %d", ErrModel, t, depth)
		}
		if len(tree.LeafValues) != 1<<depth {
			return nil, fmt.Errorf("%w: tree %d has %d leaf values for depth %d", ErrModel, t, len(tree.LeafValues), depth)
		}
		for _, sp := range tree.Splits {
			if sp.SplitType != "FloatFeature" {
				return nil, fmt.Errorf("%w: split type %q", ErrModel, sp.SplitType)
			}
			fidx, ok := byIndex[sp.FloatFeatureIndex]
			if !ok {
				return nil, fmt.Errorf("%w: split on unknown feature %d", ErrModel, sp.FloatFeatureIndex)
			}
			borders := m.features[fidx].borders
			b := float32(sp.Border)
			k := sort.Search(len(borders), func(i int) bool { return borders[i] >= b })
			if k == len(borders) || borders[k] != b {
				return nil, fmt.Errorf("%w: split border %v not among borders of feature %d", ErrModel, sp.Border, sp.FloatFeatureIndex)
			}
			m.splits = append(m.splits, split{feat: uint16(fidx), bin: int32(k + 1)})
		}
		m.treeDepth = append(m.treeDepth, uint8(depth))
		m.leafOffset = append(m.leafOffset, int32(len(m.leaves)))
		m.leaves = append(m.leaves, tree.LeafValues...)
	}
	if err := m.parseScaleAndBias(jm.ScaleAndBias); err != nil {
		return nil, err
	}
	return m, nil
}

// parseScaleAndBias читает поле scale_and_bias: [масштаб, [сдвиг]] или
// [масштаб, сдвиг]; отсутствие поля - масштаб 1 и сдвиг 0.
func (m *Model) parseScaleAndBias(v []any) error {
	if len(v) == 0 {
		return nil
	}
	if len(v) != 2 {
		return fmt.Errorf("%w: scale_and_bias %v", ErrModel, v)
	}
	scale, ok := v[0].(float64)
	if !ok {
		return fmt.Errorf("%w: scale %v", ErrModel, v[0])
	}
	m.scale = scale
	switch b := v[1].(type) {
	case float64:
		m.bias = b
	case []any:
		if len(b) != 1 {
			return fmt.Errorf("%w: bias %v (only one dimension is supported)", ErrModel, b)
		}
		f, ok := b[0].(float64)
		if !ok {
			return fmt.Errorf("%w: bias %v", ErrModel, b[0])
		}
		m.bias = f
	default:
		return fmt.Errorf("%w: bias %v", ErrModel, v[1])
	}
	return nil
}

// Manifest возвращает манифест модели.
func (m *Model) Manifest() Manifest {
	return m.manifest
}

// Trees возвращает число деревьев модели.
func (m *Model) Trees() int {
	return len(m.treeDepth)
}

// binsInto записывает в bins номер интервала каждого используемого признака:
// число границ, меньших значения; NaN заменяется на -Inf или +Inf по
// nan_value_treatment.
func (m *Model) binsInto(x *Row, bins []int32) {
	for i, f := range m.features {
		v := x[f.column]
		switch {
		case v != v && f.nanAsTrue:
			bins[i] = int32(len(f.borders))
		case v != v:
			bins[i] = 0
		default:
			bs := f.borders
			lo, hi := 0, len(bs)
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				if v > bs[mid] {
					lo = mid + 1
				} else {
					hi = mid
				}
			}
			bins[i] = int32(lo)
		}
	}
}

// Raw возвращает сумму листьев с масштабом и сдвигом (RawFormulaVal) для
// строки x. Бит условия вычисляется без ветвления: знак разности (порог -
// 1 - интервал) равен 1, когда интервал не меньше порога.
func (m *Model) Raw(x *Row) float64 {
	var stack [NumFeatures]int32
	bins := stack[:len(m.features)]
	m.binsInto(x, bins)
	sum := 0.0
	splits := m.splits
	for t, depth := range m.treeDepth {
		idx := uint32(0)
		for d := uint8(0); d < depth; d++ {
			sp := splits[d]
			idx |= (uint32(sp.bin-1-bins[sp.feat]) >> 31) << d
		}
		splits = splits[depth:]
		sum += m.leaves[int(m.leafOffset[t])+int(idx)]
	}
	return float64(m.scale*sum) + m.bias
}

// Probability возвращает вероятность класса 1 (артефакт координат) для
// строки x: 1 / (1 + exp(-Raw)).
func (m *Model) Probability(x *Row) float64 {
	return 1 / (1 + math.Exp(-m.Raw(x)))
}
