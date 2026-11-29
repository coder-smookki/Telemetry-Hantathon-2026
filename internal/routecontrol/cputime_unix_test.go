//go:build unix

package routecontrol

import (
	"syscall"
	"time"
)

// processCPU возвращает процессорное время процесса (пользовательское и
// системное). Тесты стоимости сравнивают его, а не время по часам: нагрузка
// на машину от других процессов растягивает время по часам, но не
// процессорное время теста, поэтому предел ловит квадратичный рост, а не
// загруженную машину.
func processCPU() time.Duration {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return time.Duration(time.Now().UnixNano())
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
