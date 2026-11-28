// Команда releasecheck проверяет состав дерева файлов перед публикацией в
// репозиторий жюри и печатает отчёт о нарушениях.
//
// Проверяются служебные каталоги и файлы, Markdown кроме корневого README.md
// и файлов лицензий, секреты и файлы ключей, файлы крупнее 5 МБ, признаки
// данных заказчика, отметки незавершённой работы в Go, длинное и среднее
// тире и символы стрелок, упоминания сторонних инструментов генерации и
// строки атрибуции, наличие корневого README.md и комментарии Go, которые не
// являются документирующими.
//
// Использование:
//
//	go run ./tools/releasecheck [-git=false] [каталог]
//
// Код выхода: 0 - нарушений нет, 1 - найдены нарушения, 2 - ошибка запуска.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

// main разбирает флаги, проверяет каталог из аргумента (по умолчанию
// текущий) и завершает процесс с кодом по результату проверки.
func main() {
	useGit := flag.Bool("git", true, "брать список файлов из git ls-files, если каталог находится в рабочем дереве git")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "использование: releasecheck [-git=false] [каталог]")
		flag.PrintDefaults()
	}
	flag.Parse()
	root := "."
	switch flag.NArg() {
	case 0:
	case 1:
		root = flag.Arg(0)
	default:
		flag.Usage()
		os.Exit(2)
	}
	n, err := run(root, *useGit, os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "releasecheck:", err)
		os.Exit(2)
	}
	if n > 0 {
		os.Exit(1)
	}
}

// run проверяет каталог root и печатает отчёт в w: способ получения списка
// файлов, их число, нарушения по одному в строке и итог. useGit разрешает
// брать список из git. Возвращает число нарушений; ошибка означает, что
// каталог не существует, не является каталогом или не читается.
func run(root string, useGit bool, w io.Writer) (int, error) {
	info, err := os.Stat(root)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, fmt.Errorf("%s: не каталог", root)
	}
	files, mode, skipped, err := listFiles(root, useGit)
	if err != nil {
		return 0, err
	}
	findings := check(root, files)
	fmt.Fprintf(w, "releasecheck: каталог %s, список файлов: %s, файлов: %d\n", root, mode, len(files))
	if skipped > 0 {
		fmt.Fprintf(w, "releasecheck: пропущено файлов в каталогах сборки (node_modules и каталоги из .gitignore): %d\n", skipped)
	}
	for _, f := range findings {
		fmt.Fprintln(w, f)
	}
	fmt.Fprintf(w, "releasecheck: нарушений: %d\n", len(findings))
	return len(findings), nil
}
