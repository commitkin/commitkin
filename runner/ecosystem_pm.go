package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func readJSONObjectFile(filePath string) (map[string]any, string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, "", err
	}
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, "", fmt.Errorf("parse %s: %w", filePath, err)
	}
	if obj == nil {
		obj = map[string]any{}
	}
	return obj, string(data), nil
}

func detectRepoPackageManager(repoDir, explicit string) (pm string, versionHint string) {
	if explicit != "" {
		return explicit, ""
	}
	if pkg, _, err := readJSONObjectFile(filepath.Join(repoDir, "package.json")); err == nil {
		if pmField, ok := pkg["packageManager"].(string); ok && strings.TrimSpace(pmField) != "" {
			name, rest, _ := strings.Cut(strings.TrimSpace(pmField), "@")
			ver, _, _ := strings.Cut(rest, "+")
			switch name {
			case "pnpm", "yarn", "npm":
				return name, ver
			}
		}
	}
	if fileExists(filepath.Join(repoDir, "pnpm-lock.yaml")) || fileExists(filepath.Join(repoDir, "pnpm-workspace.yaml")) {
		return "pnpm", ""
	}
	if fileExists(filepath.Join(repoDir, "yarn.lock")) {
		return "yarn", ""
	}
	if fileExists(filepath.Join(repoDir, "package-lock.json")) {
		return "npm", ""
	}
	return "pnpm", ""
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
