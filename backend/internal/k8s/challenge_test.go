package k8s

import (
	"testing"

	"github.com/ctf_exec/backend/internal/config"
	"github.com/ctf_exec/backend/internal/models"
)

func TestBuildChallengePodAppliesKataPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, runtime string
		requested     bool
		required      bool
		want          string
		wantError     bool
	}{
		{name: "默认运行类", runtime: "kata"},
		{name: "题目选用 Kata", runtime: " kata ", requested: true, want: "kata"},
		{name: "服务器要求 Kata", runtime: "kata", required: true, want: "kata"},
		{name: "服务器要求 Kata 但运行类为空", required: true, wantError: true},
		{name: "题目选用 Kata 但运行类为空", requested: true, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := &models.ContainerRuntimeSpec{ImageName: "challenge", ImageTag: "test", ChallengePort: 8080, UseKata: tc.requested}
			cfg := &config.Config{Container: config.ContainerConfig{RequireKata: tc.required, KataRuntimeClass: tc.runtime}}
			pod, err := BuildChallengePod("ctf", "challenge", spec, cfg, nil)
			if tc.wantError {
				if err == nil || pod != nil {
					t.Fatal("缺少 Kata 运行类时应拒绝生成 Pod")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got string
			if pod.Spec.RuntimeClassName != nil {
				got = *pod.Spec.RuntimeClassName
			}
			if got != tc.want {
				t.Fatalf("RuntimeClass 为 %q，预期 %q", got, tc.want)
			}
		})
	}
}
