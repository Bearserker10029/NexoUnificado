package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"
)

type limitedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (w *limitedBuffer) Write(data []byte) (int, error) {
	if w.buffer.Len()+len(data) > w.limit {
		return 0, errors.New("salida demasiado grande")
	}
	return w.buffer.Write(data)
}

func runPDFToText(ctx context.Context, data []byte) (string, error) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		return "", errors.New("pdftotext no disponible")
	}
	commandContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	command := exec.CommandContext(commandContext, "pdftotext", "-f", "1", "-l", "10", "-enc", "UTF-8", "-", "-")
	command.Stdin = bytes.NewReader(data)
	output := &limitedBuffer{limit: maxFileBytes}
	command.Stdout = output
	command.Stderr = io.Discard
	if err := command.Run(); err != nil {
		return "", err
	}
	return strings.ReplaceAll(output.buffer.String(), "\f", "\n"), nil
}
