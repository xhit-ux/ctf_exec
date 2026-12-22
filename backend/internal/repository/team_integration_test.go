//go:build integration

package repository

import (
	"database/sql"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestTeamMembershipConcurrency(t *testing.T) {
	dsn, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName != "ctf_exec" {
		t.Fatal("请配置独立的 MySQL 测试数据库 CTF_TEST_MYSQL")
	}
	host, _, err := net.SplitHostPort(dsn.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("测试数据库必须绑定本机回环地址")
	}
	db, err := sql.Open("mysql", dsn.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	users, teams := NewUserRepository(db), NewTeamRepository(db)
	passwordHash, err := utils.HashPassword(uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	createUser := func(t *testing.T) string {
		t.Helper()
		name := "team_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: name + "@example.invalid"}, passwordHash, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DELETE FROM users WHERE id = ?", user.ID); err != nil {
				t.Error(err)
			}
		})
		return user.ID
	}
	createTeam := func(t *testing.T, userID string) *models.Team {
		t.Helper()
		team, err := teams.CreateTeam(userID, uuid.NewString()[:16])
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DELETE FROM teams WHERE id = ?", team.ID); err != nil {
				t.Error(err)
			}
		})
		return team
	}
	assertOneWinner := func(t *testing.T, actions ...func() error) {
		t.Helper()
		start := make(chan struct{})
		results := make(chan error, len(actions))
		var waiting sync.WaitGroup
		waiting.Add(len(actions))
		for _, action := range actions {
			go func() {
				waiting.Done()
				<-start
				results <- action()
			}()
		}
		waiting.Wait()
		close(start)
		successes := 0
		for range actions {
			err := <-results
			switch {
			case err == nil:
				successes++
			case errors.Is(err, apperr.ErrConflict):
			default:
				t.Errorf("并发请求返回意外错误 %v", err)
			}
		}
		if successes != 1 {
			t.Fatalf("成功 %d 次，预期 1 次", successes)
		}
	}

	t.Run("队伍最后一个名额", func(t *testing.T) {
		team := createTeam(t, createUser(t))
		for range 3 {
			if err := teams.JoinTeam(createUser(t), team.InviteCode); err != nil {
				t.Fatal(err)
			}
		}
		first, second := createUser(t), createUser(t)
		assertOneWinner(t,
			func() error { return teams.JoinTeam(first, team.InviteCode) },
			func() error { return teams.JoinTeam(second, team.InviteCode) },
		)
		members, err := teams.GetTeamMembers(team.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(members) != 5 {
			t.Fatalf("队伍有 %d 人，预期 5 人", len(members))
		}
	})

	t.Run("同时加入两支队伍", func(t *testing.T) {
		first, second := createTeam(t, createUser(t)), createTeam(t, createUser(t))
		user := createUser(t)
		assertOneWinner(t,
			func() error { return teams.JoinTeam(user, first.InviteCode) },
			func() error { return teams.JoinTeam(user, second.InviteCode) },
		)
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM team_members WHERE user_id = ?", user).Scan(&count); err != nil || count != 1 {
			t.Fatalf("用户的成员记录数为 %d，预期 1，查询错误 %v", count, err)
		}
	})

	t.Run("同时创建和加入", func(t *testing.T) {
		existing := createTeam(t, createUser(t))
		user := createUser(t)
		name := uuid.NewString()[:16]
		t.Cleanup(func() {
			if _, err := db.Exec("DELETE FROM teams WHERE name = ? AND leader_id = ?", name, user); err != nil {
				t.Error(err)
			}
		})
		assertOneWinner(t,
			func() error {
				_, err := teams.CreateTeam(user, name)
				return err
			},
			func() error { return teams.JoinTeam(user, existing.InviteCode) },
		)
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM team_members WHERE user_id = ?", user).Scan(&count); err != nil || count != 1 {
			t.Fatalf("用户的成员记录数为 %d，预期 1，查询错误 %v", count, err)
		}
		var firstKind, teamID string
		if err := db.QueryRow(`SELECT e.first_membership_kind, tm.team_id
			FROM team_creation_eligibility e JOIN team_members tm ON tm.user_id = e.user_id
			WHERE e.user_id = ?`, user).Scan(&firstKind, &teamID); err != nil {
			t.Fatal(err)
		}
		remaining := 3
		if teamID != existing.ID {
			remaining = 2
			if firstKind != "create" {
				t.Fatalf("成功创建后的首次组队类型 %s", firstKind)
			}
			if _, err := teams.CreateTeam(user, name); !errors.Is(err, apperr.ErrConflict) {
				t.Fatalf("重复创建返回 %v", err)
			}
		} else {
			if firstKind != "join" {
				t.Fatalf("成功加入后的首次组队类型 %s", firstKind)
			}
			if err := teams.JoinTeam(user, existing.InviteCode); !errors.Is(err, apperr.ErrConflict) {
				t.Fatalf("重复加入返回 %v", err)
			}
		}
		got, err := teams.GetTeamCreationEligibility(user)
		if err != nil || got.FirstMembership != "used" ||
			got.RemainingCreations == nil || *got.RemainingCreations != remaining {
			t.Fatalf("并发与重试后的资格 %+v，期望剩余 %d，查询错误 %v", got, remaining, err)
		}
	})
}
