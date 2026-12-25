package repositorytest

import (
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// runUsers checks the records of the people who use the UI (UI-Q19).
func runUsers(t *testing.T, binding Binding) {
	first := time.Date(2026, 12, 24, 9, 30, 15, 123456000, time.UTC)
	see := func(t *testing.T, users repository.Users, user, want repository.User) {
		t.Helper()
		got, err := users.See(t.Context(), user)
		if err != nil {
			t.Fatalf("See(%+v) error = %v", user, err)
		}
		if !got.FirstSeen.Equal(want.FirstSeen) {
			t.Errorf("See(%+v) came first at %s, want %s", user, got.FirstSeen, want.FirstSeen)
		}
		got.FirstSeen = want.FirstSeen
		if got != want {
			t.Errorf("See(%+v) = %+v, want %+v", user, got, want)
		}
	}
	t.Run("AUserKeepsWhenTheyCameFirstAndTakesOverTheirName", func(t *testing.T) {
		users := binding.Open(t).Users
		ann := repository.User{ID: "ann", Name: "Ann", Email: "ann@corp.example", FirstSeen: first}
		later := func(name, email string) repository.User {
			return repository.User{ID: "ann", Name: name, Email: email, FirstSeen: first.Add(time.Hour)}
		}
		stored := func(name, email string) repository.User {
			return repository.User{ID: "ann", Name: name, Email: email, FirstSeen: first}
		}
		see(t, users, ann, ann)
		see(t, users, later("Ann", "ann@corp.example"), ann)
		see(t, users, later("Ann Nowak", "ann@corp.example"), stored("Ann Nowak", "ann@corp.example"))
		see(t, users, later("Ann Nowak", ""), stored("Ann Nowak", ""))
		see(t, users, repository.User{ID: "bob", Name: "Ann Nowak", FirstSeen: first.Add(time.Minute)}, repository.User{ID: "bob", Name: "Ann Nowak", FirstSeen: first.Add(time.Minute)})
		see(t, users, later("Ann Nowak", ""), stored("Ann Nowak", ""))
	})
	t.Run("AUserHasAnIDANameAndATime", func(t *testing.T) {
		users := binding.Open(t).Users
		for _, user := range []repository.User{{Name: "Ann", FirstSeen: first}, {ID: "ann", FirstSeen: first}, {ID: "ann", Name: "Ann"}, {ID: "ann\x00", Name: "Ann", FirstSeen: first}} {
			if _, err := users.See(t.Context(), user); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("See(%+v) error = %v, want ErrInvalid", user, err)
			}
		}
	})
}
