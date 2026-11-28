// Команда transitlab-plan собирает опубликованный план domain.Plan одного
// профиля источника из файлов заказчика: геометрии прямого и обратного
// направлений (WKT LINESTRING), координат остановок (CSV direction,
// point_order, name, latitude, longitude) и расписания в формате
// schedule.json (плановые времена остановок по кругорейсам). Первая и
// последняя остановки каждого направления помечаются КП (демонстрационная
// настройка: КП задаёт пользователь). Результат записывается в JSON (-out)
// и используется ядром, API и симулятором.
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
	flag.StringVar(&in.ServiceDate, "service-date", "", "дата рейсов в формате YYYY-MM-DD")
	flag.StringVar(&in.Timezone, "tz", "+05:00", "часовой пояс расписания: IANA-имя или смещение вида +05:00")
	flag.StringVar(&in.Route, "route", "", "номер маршрута; входит в идентификаторы вариантов и рейсов")
	flag.StringVar(&in.Profile, "profile", "CTRL-RZV", "профиль источника данных")
	flag.StringVar(&in.PlanVersion, "plan-version", "", "версия плана; пусто - <профиль>/<дата>")
	flag.StringVar(&in.VehicleID, "vehicle", "", "устройство, выполняющее все рейсы плана; пусто - не назначено")
	out := flag.String("out", "", "путь к JSON плана")
	flag.Parse()
	if err := run(in, *out); err != nil {
		log.Fatal(err)
	}
}

// run собирает план по входным файлам in, печатает предупреждения и сводку
// и записывает план в out. Ошибка возвращается при отсутствии обязательных
// флагов, ошибках чтения и разбора файлов и несогласованных данных.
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
	fmt.Printf("план %s (%s, пояс %s): вариантов %d, остановок %d, рейсов %d -> %s\n",
		p.PlanVersion, p.SourceProfile, p.Timezone, len(p.Patterns), stops, len(p.Trips), out)
	return nil
}
