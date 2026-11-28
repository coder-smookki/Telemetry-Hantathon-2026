package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strings"
	"unicode/utf8"
)

// directivePattern - директивы компилятора, допустимые вне документирующих
// комментариев.
var directivePattern = regexp.MustCompile(`^//go:(build|embed|generate)(\s|$)`)

// unfinishedPattern - отметки незавершённой работы в комментариях Go.
var unfinishedPattern = regexp.MustCompile(`\b(TODO|FIXME)\b`)

// excerptRunes - наибольшая длина цитаты комментария в отчёте, символов.
const excerptRunes = 60

// checkGoComments разбирает исходный текст src файла rel и возвращает
// нарушения двух видов. go-comment - группа комментариев, которая не
// является документацией пакета, объявления верхнего уровня, спецификации
// типа или значения, поля структуры или метода интерфейса вне тел функций
// и не состоит только из директив компилятора. todo - отметка
// незавершённой работы в любом комментарии. Если файл не разбирается,
// возвращается одно нарушение go-parse.
func checkGoComments(rel string, src []byte) []Finding {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
	if err != nil {
		return []Finding{{Rule: ruleGoParse, Path: rel, Message: err.Error()}}
	}
	docs := docGroups(file)
	bodies := functionBodies(file)
	var out []Finding
	for _, g := range file.Comments {
		for _, c := range g.List {
			if unfinishedPattern.MatchString(c.Text) {
				out = append(out, Finding{Rule: ruleTodo, Path: rel, Line: fset.Position(c.Pos()).Line, Message: "отметка незавершённой работы в комментарии"})
			}
		}
		if onlyDirectives(g) || (docs[g] && !inside(bodies, g.Pos())) {
			continue
		}
		out = append(out, Finding{Rule: ruleGoComment, Path: rel, Line: fset.Position(g.Pos()).Line, Message: "комментарий вне документации: " + excerpt(g.List[0].Text)})
	}
	return out
}

// docGroups возвращает множество документирующих групп комментариев файла:
// пакета, объявлений верхнего уровня, спецификаций типов и значений, полей
// структур и методов интерфейсов.
func docGroups(file *ast.File) map[*ast.CommentGroup]bool {
	docs := map[*ast.CommentGroup]bool{}
	add := func(g *ast.CommentGroup) {
		if g != nil {
			docs[g] = true
		}
	}
	add(file.Doc)
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			add(d.Doc)
		case *ast.GenDecl:
			add(d.Doc)
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					add(s.Doc)
				case *ast.ValueSpec:
					add(s.Doc)
				}
			}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		var fields *ast.FieldList
		switch t := n.(type) {
		case *ast.StructType:
			fields = t.Fields
		case *ast.InterfaceType:
			fields = t.Methods
		}
		if fields != nil {
			for _, f := range fields.List {
				add(f.Doc)
			}
		}
		return true
	})
	return docs
}

// functionBodies возвращает интервалы позиций тел всех функций файла,
// включая функциональные литералы.
func functionBodies(file *ast.File) [][2]token.Pos {
	var out [][2]token.Pos
	ast.Inspect(file, func(n ast.Node) bool {
		switch t := n.(type) {
		case *ast.FuncDecl:
			if t.Body != nil {
				out = append(out, [2]token.Pos{t.Body.Lbrace, t.Body.Rbrace})
			}
		case *ast.FuncLit:
			out = append(out, [2]token.Pos{t.Body.Lbrace, t.Body.Rbrace})
		}
		return true
	})
	return out
}

// inside сообщает, лежит ли позиция pos строго внутри одного из интервалов
// spans.
func inside(spans [][2]token.Pos, pos token.Pos) bool {
	for _, s := range spans {
		if pos > s[0] && pos < s[1] {
			return true
		}
	}
	return false
}

// onlyDirectives сообщает, состоит ли группа комментариев только из
// директив //go:build, //go:embed и //go:generate.
func onlyDirectives(g *ast.CommentGroup) bool {
	for _, c := range g.List {
		if !directivePattern.MatchString(c.Text) {
			return false
		}
	}
	return true
}

// excerpt возвращает первую строку комментария text в кавычках, сокращённую
// до excerptRunes символов.
func excerpt(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	if utf8.RuneCountInString(line) > excerptRunes {
		line = string([]rune(line)[:excerptRunes]) + "..."
	}
	return fmt.Sprintf("%q", line)
}
