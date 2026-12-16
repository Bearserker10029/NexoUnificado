// SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

// Generación de los archivos que el asistente crea (docx, xlsx, pdf, csv) y edición
// de celdas en xlsx. Solo biblioteca estándar: el modelo entrega texto (Markdown
// sencillo o CSV) y aquí se convierte al formato pedido.

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// buildFile convierte el texto en los bytes y el tipo MIME de la extensión pedida.
func buildFile(extension, content string) ([]byte, string, error) {
	switch extension {
	case ".md":
		return []byte(content), "text/markdown; charset=utf-8", nil
	case ".txt":
		return []byte(content), "text/plain; charset=utf-8", nil
	case ".csv":
		// El BOM hace que Excel respete las tildes.
		return []byte("\xEF\xBB\xBF" + content), "text/csv; charset=utf-8", nil
	case ".docx":
		data, err := buildDOCX(content)
		return data, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", err
	case ".xlsx":
		data, err := buildXLSX(content)
		return data, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", err
	case ".pdf":
		return composePDF(content), "application/pdf", nil
	}
	return nil, "", fmt.Errorf("formato no soportado: %s", extension)
}

func xmlEscape(value string) string {
	var out strings.Builder
	_ = xml.EscapeText(&out, []byte(value))
	return out.String()
}

// block es una línea ya interpretada: título (nivel 1 a 3), viñeta, fila de tabla o párrafo.
type block struct {
	level  int
	bullet bool
	cells  []string
	text   string
}

var (
	tableRule    = regexp.MustCompile(`^[\s|:-]+$`)
	emphasisMark = regexp.MustCompile("\\*\\*|__|`")
)

func parseBlocks(content string) []block {
	var blocks []block
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		line = emphasisMark.ReplaceAllString(strings.TrimRight(line, " \t"), "")
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") && len(trimmed) > 1:
			if tableRule.MatchString(trimmed) {
				continue
			}
			cells := strings.Split(strings.Trim(trimmed, "|"), "|")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			blocks = append(blocks, block{cells: cells})
		case strings.HasPrefix(trimmed, "#"):
			level := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
			blocks = append(blocks, block{level: min(level, 3), text: strings.TrimSpace(trimmed[level:])})
		case strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* "):
			blocks = append(blocks, block{bullet: true, text: strings.TrimSpace(trimmed[2:])})
		default:
			blocks = append(blocks, block{text: line})
		}
	}
	return blocks
}

func zipFiles(files [][2]string) ([]byte, error) {
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, file := range files {
		entry, err := writer.Create(file[0])
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(entry, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+file[1]); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

const (
	relsNS      = `http://schemas.openxmlformats.org/package/2006/relationships`
	officeRelNS = `http://schemas.openxmlformats.org/officeDocument/2006/relationships`
)

func rootRels(target string) string {
	return `<Relationships xmlns="` + relsNS + `"><Relationship Id="rId1" Type="` + officeRelNS + `/officeDocument" Target="` + target + `"/></Relationships>`
}

func contentTypes(overrides string) string {
	return `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` + overrides + `</Types>`
}

func docxRun(text string, bold bool, size int) string {
	properties := ""
	if bold {
		properties += "<w:b/>"
	}
	if size > 0 {
		properties += `<w:sz w:val="` + strconv.Itoa(size) + `"/>`
	}
	return "<w:r><w:rPr>" + properties + `</w:rPr><w:t xml:space="preserve">` + xmlEscape(text) + "</w:t></w:r>"
}

func buildDOCX(content string) ([]byte, error) {
	var body strings.Builder
	inTable, firstRow := false, false
	for _, item := range parseBlocks(content) {
		if item.cells != nil {
			if !inTable {
				inTable, firstRow = true, true
				body.WriteString(`<w:tbl><w:tblPr><w:tblW w:w="5000" w:type="pct"/><w:tblBorders>`)
				for _, side := range []string{"top", "left", "bottom", "right", "insideH", "insideV"} {
					body.WriteString("<w:" + side + ` w:val="single" w:sz="4" w:color="808080"/>`)
				}
				body.WriteString("</w:tblBorders></w:tblPr>")
			}
			body.WriteString("<w:tr>")
			for _, cell := range item.cells {
				body.WriteString("<w:tc><w:p>" + docxRun(cell, firstRow, 0) + "</w:p></w:tc>")
			}
			body.WriteString("</w:tr>")
			firstRow = false
			continue
		}
		if inTable {
			body.WriteString("</w:tbl>")
			inTable = false
		}
		switch {
		case item.level > 0:
			body.WriteString(`<w:p><w:pPr><w:spacing w:before="240" w:after="120"/><w:outlineLvl w:val="` +
				strconv.Itoa(item.level-1) + `"/></w:pPr>` + docxRun(item.text, true, 36-4*item.level) + "</w:p>")
		case item.bullet:
			body.WriteString(`<w:p><w:pPr><w:ind w:left="567" w:hanging="283"/></w:pPr>` + docxRun("• "+item.text, false, 0) + "</w:p>")
		default:
			body.WriteString("<w:p>" + docxRun(item.text, false, 0) + "</w:p>")
		}
	}
	if inTable {
		body.WriteString("</w:tbl><w:p/>")
	}
	return zipFiles([][2]string{
		{"[Content_Types].xml", contentTypes(`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>`)},
		{"_rels/.rels", rootRels("word/document.xml")},
		{"word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body.String() + `</w:body></w:document>`},
	})
}

type sheetData struct {
	name string
	rows [][]string
}

var numberPattern = regexp.MustCompile(`^-?(0|[1-9]\d{0,14})(\.\d+)?$`)

// parseSheets entiende CSV (coma o punto y coma) o tablas Markdown. Una línea
// "Hoja: Nombre" empieza otra hoja.
func parseSheets(content string) []sheetData {
	var sheets []sheetData
	var lines []string
	name := "Hoja 1"
	flush := func() {
		text := strings.TrimSpace(strings.Join(lines, "\n"))
		lines = nil
		if text == "" {
			return
		}
		var rows [][]string
		if strings.HasPrefix(text, "|") {
			for _, item := range parseBlocks(text) {
				if item.cells != nil {
					rows = append(rows, item.cells)
				}
			}
		} else {
			reader := csv.NewReader(strings.NewReader(text))
			first, _, _ := strings.Cut(text, "\n")
			if strings.Count(first, ";") > strings.Count(first, ",") {
				reader.Comma = ';'
			}
			reader.FieldsPerRecord, reader.LazyQuotes, reader.TrimLeadingSpace = -1, true, true
			rows, _ = reader.ReadAll()
		}
		sheets = append(sheets, sheetData{name, rows})
	}
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if rest, found := strings.CutPrefix(strings.TrimSpace(line), "Hoja:"); found {
			flush()
			name = strings.TrimSpace(rest)
			continue
		}
		lines = append(lines, line)
	}
	flush()
	return sheets
}

func columnName(index int) string {
	name := ""
	for index >= 0 {
		name = string(rune('A'+index%26)) + name
		index = index/26 - 1
	}
	return name
}

func sheetTitle(name string, number int) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]:*?/\`, r) {
			return ' '
		}
		return r
	}, name))
	if name == "" {
		name = "Hoja " + strconv.Itoa(number)
	}
	return truncateRunes(name, 31)
}

// buildXLSX escribe textos como texto y números como número. No escribe fórmulas:
// un "=..." llegado del modelo o de un archivo queda como texto inerte.
func buildXLSX(content string) ([]byte, error) {
	sheets := parseSheets(content)
	if len(sheets) == 0 {
		return nil, fmt.Errorf("no hay filas para la hoja de cálculo")
	}
	var list, relations, overrides strings.Builder
	files := [][2]string{}
	used := map[string]bool{}
	for index, sheet := range sheets {
		number := strconv.Itoa(index + 1)
		title := sheetTitle(sheet.name, index+1)
		if used[strings.ToLower(title)] {
			title = "Hoja " + number
		}
		used[strings.ToLower(title)] = true
		var rows strings.Builder
		for r, row := range sheet.rows {
			rows.WriteString(`<row r="` + strconv.Itoa(r+1) + `">`)
			for c, value := range row {
				reference := columnName(c) + strconv.Itoa(r+1)
				if numberPattern.MatchString(value) {
					rows.WriteString(`<c r="` + reference + `"><v>` + value + `</v></c>`)
				} else {
					rows.WriteString(`<c r="` + reference + `" t="inlineStr"><is><t xml:space="preserve">` + xmlEscape(value) + `</t></is></c>`)
				}
			}
			rows.WriteString("</row>")
		}
		list.WriteString(`<sheet name="` + xmlEscape(title) + `" sheetId="` + number + `" r:id="rId` + number + `"/>`)
		relations.WriteString(`<Relationship Id="rId` + number + `" Type="` + officeRelNS + `/worksheet" Target="worksheets/sheet` + number + `.xml"/>`)
		overrides.WriteString(`<Override PartName="/xl/worksheets/sheet` + number + `.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`)
		files = append(files, [2]string{"xl/worksheets/sheet" + number + ".xml",
			`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` + rows.String() + `</sheetData></worksheet>`})
	}
	files = append(files,
		[2]string{"[Content_Types].xml", contentTypes(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` + overrides.String())},
		[2]string{"_rels/.rels", rootRels("xl/workbook.xml")},
		[2]string{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="` + officeRelNS + `"><sheets>` + list.String() + `</sheets></workbook>`},
		[2]string{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="` + relsNS + `">` + relations.String() + `</Relationships>`},
	)
	return zipFiles(files)
}

var (
	worksheetPattern = regexp.MustCompile(`^xl/worksheets/[^/]+\.xml$`)
	textNode         = regexp.MustCompile(`(<t(?: [^>]*)?>)([^<]*)(</t>)`)
	numberCell       = regexp.MustCompile(`(<c [^>]*?)( t="n")?(>)<v>([^<]*)</v>(</c>)`)
)

// editXLSX reemplaza un texto o número que debe aparecer en una sola celda. Las
// celdas con fórmula no se tocan.
func editXLSX(data []byte, find, replace string) ([]byte, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(reader.File) > maxZipFiles {
		return nil, errEditTooBig
	}
	parts := make([][]byte, len(reader.File))
	for i, file := range reader.File {
		if file.UncompressedSize64 > maxZipEntry ||
			(file.CompressedSize64 > 0 && file.UncompressedSize64/file.CompressedSize64 > maxZipRatio) {
			return nil, errEditTooBig
		}
		stream, err := file.Open()
		if err != nil {
			return nil, err
		}
		parts[i], err = io.ReadAll(io.LimitReader(stream, maxZipEntry))
		stream.Close()
		if err != nil {
			return nil, err
		}
	}
	// Se recorre dos veces: primero se cuenta, luego se cambia la única coincidencia.
	escaped := xmlEscape(find)
	matches := 0
	walk := func(apply bool) {
		for i, file := range reader.File {
			isSheet := worksheetPattern.MatchString(file.Name)
			if !isSheet && file.Name != "xl/sharedStrings.xml" {
				continue
			}
			parts[i] = textNode.ReplaceAllFunc(parts[i], func(node []byte) []byte {
				groups := textNode.FindSubmatch(node)
				text := string(groups[2])
				count := strings.Count(text, escaped)
				if !apply {
					matches += count
					return node
				}
				if count == 0 {
					return node
				}
				return []byte(string(groups[1]) + strings.Replace(text, escaped, xmlEscape(replace), 1) + string(groups[3]))
			})
			if !isSheet {
				continue
			}
			parts[i] = numberCell.ReplaceAllFunc(parts[i], func(cell []byte) []byte {
				groups := numberCell.FindSubmatch(cell)
				// Las celdas de texto compartido (t="s") guardan un índice, no un valor.
				if bytes.Contains(groups[1], []byte(` t="`)) || string(groups[4]) != find {
					return cell
				}
				if !apply {
					matches++
					return cell
				}
				if numberPattern.MatchString(replace) {
					return []byte(string(groups[1]) + ">" + "<v>" + replace + "</v></c>")
				}
				return []byte(string(groups[1]) + ` t="inlineStr"><is><t>` + xmlEscape(replace) + `</t></is></c>`)
			})
		}
	}
	walk(false)
	switch {
	case matches == 0:
		return nil, errEditNoMatch
	case matches > 1:
		return nil, errEditAmbiguous
	}
	walk(true)
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for i, file := range reader.File {
		entry, err := writer.CreateHeader(&zip.FileHeader{Name: file.Name, Method: zip.Deflate, Modified: file.Modified})
		if err != nil {
			return nil, err
		}
		if _, err := entry.Write(parts[i]); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// winAnsi convierte a la codificación de las fuentes base del PDF.
func winAnsi(value string) string {
	var out strings.Builder
	for _, r := range value {
		switch {
		case r == '\\' || r == '(' || r == ')':
			out.WriteByte('\\')
			out.WriteByte(byte(r))
		case r >= 32 && r < 127 || r >= 160 && r <= 255:
			out.WriteByte(byte(r))
		case r == '•':
			out.WriteByte(0x95)
		case r == '–' || r == '—':
			out.WriteByte(0x96)
		case r == '‘' || r == '’':
			out.WriteByte('\'')
		case r == '“' || r == '”':
			out.WriteByte('"')
		case r == '€':
			out.WriteByte(0x80)
		case r == '\t':
			out.WriteByte(' ')
		default:
			out.WriteByte('?')
		}
	}
	return out.String()
}

func wrapText(text string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		for len([]rune(word)) > width {
			runes := []rune(word)
			lines, word = append(lines, string(runes[:width])), string(runes[width:])
		}
		switch {
		case line == "":
			line = word
		case len([]rune(line))+1+len([]rune(word)) <= width:
			line += " " + word
		default:
			lines, line = append(lines, line), word
		}
	}
	return append(lines, line)
}

// composePDF compone páginas A4 con Helvetica.
func composePDF(content string) []byte {
	var pages []string
	var page strings.Builder
	y := 790.0
	write := func(text, font string, size float64, indent int) {
		if y < 56 {
			pages = append(pages, page.String())
			page.Reset()
			y = 790
		}
		fmt.Fprintf(&page, "BT /%s %.0f Tf %d %.0f Td (%s) Tj ET\n", font, size, 56+indent, y, winAnsi(text))
		y -= size * 1.45
	}
	for _, item := range parseBlocks(content) {
		text, font, size, indent := item.text, "F1", 11.0, 0
		switch {
		case item.cells != nil:
			text = strings.Join(item.cells, "  |  ")
		case item.level > 0:
			font, size = "F2", float64(19-2*item.level)
			y -= 6
		case item.bullet:
			text, indent = "• "+text, 12
		}
		for _, line := range wrapText(text, int(940/size)) {
			write(line, font, size, indent)
		}
	}
	pages = append(pages, page.String())

	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>",
	}
	kids := []string{}
	for _, stream := range pages {
		number := len(objects) + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", number))
		objects = append(objects,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>", number+1),
			fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(stream), stream))
	}
	objects[1] = fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(kids), strings.Join(kids, " "))
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, object := range objects {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	start := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, start)
	return out.Bytes()
}
