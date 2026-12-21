package main

import (
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/joho/godotenv"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: migrate <up | down>")
	}

	_ = godotenv.Load()

	dbUrl := os.Getenv("DB_URL")
	if dbUrl == "" {
		log.Fatal("DB_URL is required")
	}

	m, err := migrate.New(
		"file://migrations",
		dbUrl,
	)
	if err != nil {
		log.Fatalf("migration.new : %v", err)
	}
	switch os.Args[1] {
	case "up":
		{
			err := m.Up()
			if errors.Is(err, migrate.ErrNoChange) {
				fmt.Println("no new migrations")
			} else if err != nil {
				log.Fatal(err)
			} else {
				fmt.Println("up called")
			}
		}
	case "down":
		{
			if err := m.Steps(-1); err != nil {
				log.Fatal(err)
			}
			fmt.Println("down called")
		}
	default:
		{
			log.Fatalf("unknown command : %s", os.Args[1])
		}
	}
}
