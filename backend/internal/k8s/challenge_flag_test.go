package k8s

import (
	"testing"

	"github.com/ctf_exec/backend/internal/config"
	"github.com/ctf_exec/backend/internal/models"
)

func TestBuildChallengePodMountsFlagFile(t *testing.T) {
	spec := &models.ContainerRuntimeSpec{ImageName: "challenge", ImageTag: "test", ChallengePort: 8080}
	flag := &models.ContainerFlag{Value: "verification-value", FilePath: "/run/answer"}
	cfg := &config.Config{Flag: config.FlagConfig{InitImage: "docker.io/rancher/mirrored-library-busybox:1.36.1"}}
	pod, err := BuildChallengePod("ctf", "flag-check", spec, cfg, flag)
	if err != nil {
		t.Fatal(err)
	}
	if len(pod.Spec.InitContainers) != 1 || len(pod.Spec.Volumes) != 2 || pod.Spec.Volumes[1].EmptyDir == nil {
		t.Fatal("Flag 文件应由初始化容器写入 Pod 专用临时卷")
	}
	writer := pod.Spec.InitContainers[0]
	job := pod.Spec.Containers[0]
	if len(writer.Env) != 1 || writer.Env[0].Value != flag.Value || len(job.Env) != 0 || len(job.VolumeMounts) != 2 {
		t.Fatal("Flag 值应只交给初始化容器")
	}
	mount := job.VolumeMounts[1]
	if mount.MountPath != flag.FilePath || mount.SubPath != "flag" || !mount.ReadOnly || mount.Name != writer.VolumeMounts[0].Name {
		t.Fatal("题目容器应只读挂载初始化容器写入的文件")
	}
	if _, err := BuildChallengePod("ctf", "flag-check", spec, &config.Config{}, flag); err == nil {
		t.Fatal("文件注入缺少初始化镜像时应明确失败")
	}
}
