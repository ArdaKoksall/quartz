package quartzgen

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestGeneratedClient(t *testing.T) {
	ctx := t.Context()
	db, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	client := New(db)
	user, err := client.User.CreateOne(ctx, UserCreate{Email: "alice@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	found, err := client.User.FindOne(ctx, UserByEmail(user.Email))
	if err != nil || found.ID != user.ID || found.Nickname != nil {
		t.Fatalf("unique lookup: %+v, %v", found, err)
	}
	nickname := "Alice"
	found, err = client.User.UpdateOne(ctx, UserByID(user.ID), UserUpdate{Nickname: Set(&nickname)})
	if err != nil || found.Nickname == nil || *found.Nickname != nickname {
		t.Fatalf("set nullable field: %+v, %v", found, err)
	}
	found, err = client.User.UpdateOne(ctx, UserByID(user.ID), UserUpdate{Nickname: Set[*string](nil)})
	if err != nil || found.Nickname != nil {
		t.Fatalf("clear nullable field: %+v, %v", found, err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	post, err := client.Post.CreateOne(ctx, PostCreate{Author: user.ID, Published: true, Score: 4.5, CreatedAt: now})
	if err != nil || !post.CreatedAt.Equal(now) {
		t.Fatalf("create related post: %+v, %v", post, err)
	}
	if _, err := client.Post.CreateOne(ctx, PostCreate{Author: -1, CreatedAt: now}); err == nil {
		t.Fatal("foreign key accepted a nonexistent user")
	}
	posts, err := client.Post.FindMany(ctx, PostFindMany{Where: PostFilter{Author: &user.ID, Title: Set[*string](nil)}, Limit: 1})
	if err != nil || len(posts) != 1 || posts[0].ID != post.ID {
		t.Fatalf("filter related post: %+v, %v", posts, err)
	}
	if _, err := client.Post.DeleteOne(ctx, PostByID(post.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Post.FindOne(ctx, PostByID(post.ID)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("find deleted post: %v", err)
	}
	if _, err := client.User.DeleteOne(ctx, UserByID(user.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Empty.CreateOne(ctx, EmptyCreate{}); err != nil {
		t.Fatal(err)
	}
	items, err := client.Empty.FindMany(ctx, EmptyFindMany{})
	if err != nil || len(items) != 1 {
		t.Fatalf("list zero-column table: %v, %v", items, err)
	}
}
