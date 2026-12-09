package main

//go:generate go run ../.. generate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/joho/godotenv"

	"github.com/ArdaKoksall/quartz/examples/basic/quartzgen"
)

const usage = `Usage:
  basic create <email>
  basic find <id>
  basic edit <id> <email>
  basic delete <id>`

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	user, err := run(ctx, os.Args[1:])
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(user)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) (quartzgen.User, error) {
	argumentCounts := map[string]int{"create": 2, "find": 2, "edit": 3, "delete": 2}
	if len(args) == 0 || len(args) != argumentCounts[args[0]] {
		return quartzgen.User{}, errors.New(usage)
	}
	var id int32
	if args[0] != "create" {
		parsed, err := strconv.ParseInt(args[1], 10, 32)
		if err != nil {
			return quartzgen.User{}, fmt.Errorf("invalid user ID %q", args[1])
		}
		id = int32(parsed)
	}

	_ = godotenv.Load()
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return quartzgen.User{}, errors.New("set DATABASE_URL in the environment or .env")
	}
	db, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		return quartzgen.User{}, fmt.Errorf("connect to the example database: %w", err)
	}
	defer db.Close(context.Background())
	client := quartzgen.New(db)

	switch args[0] {
	case "create":
		return client.User.CreateOne(ctx, quartzgen.UserCreate{Email: args[1]})
	case "find":
		return client.User.FindOne(ctx, quartzgen.UserByID(id))
	case "edit":
		email := args[2]
		return client.User.UpdateOne(ctx, quartzgen.UserByID(id), quartzgen.UserUpdate{Email: &email})
	case "delete":
		return client.User.DeleteOne(ctx, quartzgen.UserByID(id))
	default:
		return quartzgen.User{}, errors.New(usage)
	}
}
