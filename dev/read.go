package dev

import "os"

func osRead(path string) ([]byte, error) { return os.ReadFile(path) }
