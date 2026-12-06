package config

import "testing"

func TestLoadContainerKataPolicy(t *testing.T) {
	t.Setenv("CONTAINER_REQUIRE_KATA", "true")
	t.Setenv("KATA_RUNTIME_CLASS", " kata ")
	cfg, err := loadContainerConfig()
	if err != nil || !cfg.RequireKata || cfg.KataRuntimeClass != "kata" {
		t.Fatalf("应读取服务器的 Kata 运行策略：%+v, %v", cfg, err)
	}
	t.Setenv("KATA_RUNTIME_CLASS", " ")
	if _, err := loadContainerConfig(); err == nil {
		t.Fatal("Kata 运行类为空时应拒绝启动")
	}
	t.Setenv("KATA_RUNTIME_CLASS", "kata")
	t.Setenv("CONTAINER_REQUIRE_KATA", "invalid")
	if _, err := loadContainerConfig(); err == nil {
		t.Fatal("无效的 Kata 开关应拒绝启动")
	}
}
