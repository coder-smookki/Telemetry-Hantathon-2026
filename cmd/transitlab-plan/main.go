// Команда transitlab-plan собирает опубликованный план domain.Plan одного
// профиля источника из файлов заказчика: геометрии прямого и обратного
// направлений (WKT LINESTRING), координат остановок (CSV direction,
// point_order, name, latitude, longitude) и расписания в формате
// schedule.json (плановые времена остановок по кругорейсам). Первая и
// последняя остановки каждого направления помечаются КП (демонстрационная
// настройка: КП задаёт пользователь). Времена расписания - время суток
// обслуживания (24:05 - рейс после полуночи своего дня), идентификаторы
// рейсов устойчивы к вставке кругорейса, с календарём (-calendar,
// -day-type) план хранит календарь и строки расписания. Перед записью план
// проверяется (plan.Validate): ошибки останавливают сборку, предупреждения
// печатаются и записываются в план. Результат записывается в JSON (-out) и
// используется ядром, API и симулятором.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

func main() {
	in := planInput{}
	flag.StringVar(&in.ForwardPath, "forward", "", "WKT LINESTRING прямого направления")
	flag.StringVar(&in.ReversePath, "reverse", "", "WKT LINESTRING обратного направления")
	flag.StringVar(&in.StopsPath, "stops", "", "CSV координат остановок (direction, point_order, name, latitude, longitude)")
	flag.StringVar(&in.SchedulePath, "schedule", "", "JSON расписания с плановыми временами остановок по кругорейсам")
	flag.StringVar(&in.ServiceDate, "service-date", "", "дата обслуживания рейсов в формате YYYY-MM-DD")
	flag.StringVar(&in.Timezone, "tz", "+05:00", "часовой пояс расписания: IANA-имя (для новых планов) или смещение вида +05:00")
	flag.StringVar(&in.Route, "route", "", "номер маршрута; входит в идентификаторы вариантов и рейсов")
	flag.StringVar(&in.Profile, "profile", "CTRL-RZV", "профиль источника данных")
	flag.StringVar(&in.PlanVersion, "plan-version", "", "версия плана; пусто - <профиль>/<дата>")
	flag.StringVar(&in.VehicleID, "vehicle", "", "ТС, выполняющее все рейсы плана; пусто - по наряду")
	flag.StringVar(&in.BlockID, "block", "", "выход (блок рейсов одного ТС) всех кругорейсов расписания; входит в идентификатор рейса")
	flag.StringVar(&in.TripIDs, "trip-ids", tripIDsStable, "идентификаторы рейсов: stable (<маршрут>/<дата>/<F|R>/<ЧЧММ>[/<выход>]) или round (<маршрут>/<дата>/<кругорейс><F|R>, как в контрольной точке 1)")
	flag.StringVar(&in.TenantID, "tenant", "", "арендатор плана в реестре планов")
	flag.StringVar(&in.EffectiveFrom, "effective-from", "", "начало действия версии плана, RFC 3339; пусто - с публикации")
	flag.StringVar(&in.ServiceDayStart, "service-day-start", "00:00", "начало суток обслуживания (конец даты суточного наряда), ЧЧ:ММ местного времени")
	flag.StringVar(&in.CalendarPath, "calendar", "", "JSON календаря обслуживания (типы дней, праздники, исключения); вместе с -day-type")
	flag.StringVar(&in.DayType, "day-type", "", "тип дня календаря, к которому относится расписание")
	flag.BoolVar(&in.TrimPastLastStop, "trim-past-last-stop", false, "задать конец рейса по первому подходу к последней остановке, если линия продолжается после неё (по умолчанию выключено)")
	flag.BoolVar(&in.CheckpointsRequired, "checkpoints-required", true, "критерий A включён: у каждого варианта должен быть КП с плановым временем в каждом рейсе")
	flag.Float64Var(&in.StopRadiusM, "stop-radius", 200, "радиус посещения остановки для проверки плана, м")
	out := flag.String("out", "", "путь к JSON плана")
	flag.Parse()
	if err := run(in, *out); err != nil {
		log.Fatal(err)
	}
}

// run собирает план по входным файлам in, печатает предупреждения и сводку
// и записывает план в out. Ошибка возвращается при отсутствии обязательных
// флагов, ошибках чтения и разбора файлов, несогласованных данных и
// ошибках проверки плана (план тогда не записывается).
func run(in planInput, out string) error {
	if out == "" {
		return fmt.Errorf("flag -out is required")
	}
	p, warnings, err := buildPlan(in)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "предупреждение:", w)
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
		return err
	}
	stops := 0
	for _, pat := range p.Patterns {
		stops += len(pat.Stops)
	}
	fmt.Printf("план %s (%s, пояс %s, дата %s): вариантов %d, остановок %d, рейсов %d, предупреждений проверки %d -> %s\n",
		p.PlanVersion, p.SourceProfile, p.Timezone, p.ServiceDate, len(p.Patterns), stops, len(p.Trips), len(p.Issues), out)
	return nil
}
