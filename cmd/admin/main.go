package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/stillroom-cinema/stillroom-engine/internal/db"
	"github.com/stillroom-cinema/stillroom-engine/internal/repository/postgres"
	"github.com/stillroom-cinema/stillroom-engine/internal/service"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: admin bootstrap")
		os.Exit(1)
	}

	switch os.Args[1] {
	case "bootstrap":
		if err := runBootstrap(); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		fmt.Fprintln(os.Stderr, "usage: admin bootstrap")
		os.Exit(1)
	}
}

func runBootstrap() error {
	_ = godotenv.Load()

	dbUrl := os.Getenv("DB_URL")
	if dbUrl == "" {
		return errors.New("DB_URL is required")
	}

	creds, err := readCredentialsFromEnv()
	if err != nil {
		return err
	}

	conn, err := db.Connect(dbUrl)
	if err != nil {
		return errors.New("failed to connect to database")
	}
	defer conn.Close()

	userRepo := postgres.NewUserRepository(conn)
	adminService := service.NewAdminService(userRepo)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	err = adminService.BootstrapAdmin(ctx, creds)
	if errors.Is(err, types.ErrAdminAlreadyExists) {
		fmt.Println("administrator already exists; no changes made")
		return nil
	}
	if err != nil {
		return err
	}

	fmt.Println("initial administrator created")
	return nil
}

func readCredentialsFromEnv() (*types.RegisterRequest, error) {
	username := strings.TrimSpace(os.Getenv("ADMIN_USERNAME"))
	email := strings.TrimSpace(os.Getenv("ADMIN_EMAIL"))
	password := os.Getenv("ADMIN_PASSWORD")

	var missing []string
	if username == "" {
		missing = append(missing, "ADMIN_USERNAME")
	}
	if email == "" {
		missing = append(missing, "ADMIN_EMAIL")
	}
	if password == "" {
		missing = append(missing, "ADMIN_PASSWORD")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required environment variables: %s", strings.Join(missing, ", "))
	}

	return &types.RegisterRequest{
		Username: username,
		Email:    email,
		Password: password,
	}, nil
}
