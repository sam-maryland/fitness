package cli

import "os"

func readFileBytes(p string) ([]byte, error) { return os.ReadFile(p) }
