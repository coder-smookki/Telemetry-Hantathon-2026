//go:build !unix

package routecontrol

import "time"

// processCPU возвращает момент по часам: на системах без getrusage тест
// стоимости сравнивает время по часам.
func processCPU() time.Duration {
	return time.Duration(time.Now().UnixNano())
}
