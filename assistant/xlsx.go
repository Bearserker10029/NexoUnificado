// SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strings"
)

// maxSheetChars es el texto máximo de una hoja de cálculo que se entrega al modelo:
// una tabla necesita más que un documento corto para que el informe salga completo.
const maxSheetChars = 16000

type xlsxText struct {
	Plain string `xml:"t"`
	Runs  []struct {
		Text string `xml:"t"`
	} `xml:"r"`
}

func (t xlsxText) String() string {
	var out strings.Builder
	out.WriteString(t.Plain)
	for _, run := range t.Runs {
		out.WriteString(run.Text)
	}
	return out.String()
}

func readZipXML(reader *zip.Reader, name string, target any) error {
	for _, file := range reader.File {
		if file.Name != name {
			continue
		}
		if file.UncompressedSize64 > maxZipEntry ||
			(file.CompressedSize64 > 0 && file.UncompressedSize64/file.CompressedSize64 > maxZipRatio) {
			return errors.New("XLSX con contenido desproporcionado")
		}
		stream, err := file.Open()
		if err != nil {
			return err
		}
		defer stream.Close()
		return xml.NewDecoder(io.LimitReader(stream, maxZipEntry)).Decode(target)
	}
	return errors.New("XLSX sin " + name)
}

// extractXLSX convierte cada hoja en filas "A | B | C". Entrega los valores guardados
// (o la fórmula si no hay resultado guardado); las fechas salen como número de serie.
func extractXLSX(data []byte) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	if len(reader.File) > maxZipFiles {
		return "", errors.New("XLSX con demasiadas entradas")
	}
	var workbook struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
			ID   string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := readZipXML(reader, "xl/workbook.xml", &workbook); err != nil {
		return "", err
	}
	var relations struct {
		Items []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := readZipXML(reader, "xl/_rels/workbook.xml.rels", &relations); err != nil {
		return "", err
	}
	targets := make(map[string]string, len(relations.Items))
	for _, item := range relations.Items {
		if strings.HasPrefix(item.Target, "/") {
			targets[item.ID] = strings.TrimPrefix(item.Target, "/")
		} else {
			targets[item.ID] = path.Join("xl", item.Target)
		}
	}
	// El libro puede no tener textos compartidos.
	var shared struct {
		Items []xlsxText `xml:"si"`
	}
	_ = readZipXML(reader, "xl/sharedStrings.xml", &shared)
	var out strings.Builder
	for _, sheet := range workbook.Sheets {
		if out.Len() > maxSheetChars*4 {
			break
		}
		var content struct {
			Rows []struct {
				Cells []struct {
					Type    string   `xml:"t,attr"`
					Value   string   `xml:"v"`
					Inline  xlsxText `xml:"is"`
					Formula string   `xml:"f"`
				} `xml:"c"`
			} `xml:"sheetData>row"`
		}
		if err := readZipXML(reader, targets[sheet.ID], &content); err != nil {
			return "", err
		}
		out.WriteString("Hoja: " + sheet.Name + "\n")
		for _, row := range content.Rows {
			values := make([]string, 0, len(row.Cells))
			filled := false
			for _, cell := range row.Cells {
				value := cell.Value
				switch cell.Type {
				case "s":
					index := 0
					for _, digit := range cell.Value {
						if digit < '0' || digit > '9' || index > len(shared.Items) {
							index = len(shared.Items)
							break
						}
						index = index*10 + int(digit-'0')
					}
					value = ""
					if index < len(shared.Items) {
						value = shared.Items[index].String()
					}
				case "inlineStr":
					value = cell.Inline.String()
				}
				if value == "" && cell.Formula != "" {
					value = "(sin calcular: =" + cell.Formula + ")"
				}
				filled = filled || value != ""
				values = append(values, value)
			}
			if filled {
				out.WriteString(strings.Join(values, " | ") + "\n")
			}
			if out.Len() > maxSheetChars*4 {
				break
			}
		}
	}
	return out.String(), nil
}
