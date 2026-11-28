//go:build !race

package memstore

// raceDetector сообщает, собраны ли тесты с детектором гонок: пределы
// времени тогда больше.
const raceDetector = false
