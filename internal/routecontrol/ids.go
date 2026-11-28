package routecontrol

import (
	"fmt"
	"time"
)

// eventIDs выдаёт идентификаторы событий рейса по содержимому: рейс, вид
// события и начало события (время первого наблюдения события, для разрыва -
// последнего наблюдения перед ним). Поздние данные, добавившие более раннее
// событие, не меняют идентификаторы последующих. Совпадение основы (два
// события одного вида с одним моментом начала) разрешается суффиксом -2,
// -3 в порядке выдачи.
type eventIDs map[string]int

// next возвращает идентификатор события вида kind рейса tripID с началом at.
func (ids eventIDs) next(tripID, kind string, at time.Time) string {
	base := fmt.Sprintf("%s/%s/%s", tripID, kind, idStamp(at))
	ids[base]++
	if n := ids[base]; n > 1 {
		return fmt.Sprintf("%s-%d", base, n)
	}
	return base
}

// idStamp записывает момент в UTC в компактном виде без лишних нулей дробной
// части, например 20261124T045520Z или 20261124T045520.5Z.
func idStamp(t time.Time) string {
	return t.UTC().Format("20060102T150405.999999999") + "Z"
}
