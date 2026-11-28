//go:build !race

package routecontrol

// raceDetector сообщает, собраны ли тесты с детектором гонок: пределы
// времени тогда больше.
const raceDetector = false
