package router

import "github.com/joho/godotenv"

func Destination(config string) (string, error) {
	settings, err := godotenv.Unmarshal(config)
	if err != nil {
		return "", err
	}
	if settings["ROUTE"] == "express" {
		return "priority", nil
	}
	return "standard", nil
}
