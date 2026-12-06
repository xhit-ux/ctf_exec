package models

import "encoding/json"

type ContainerFlag struct {
	Value    string
	EnvKey   string
	FilePath string
}

type ContainerRuntimeSpec struct {
	ProblemType    string
	DeployMode     string
	UseKata        bool
	ImageName      string
	ImageTag       string
	ChallengePort  int
	CPULimit       string
	MemoryLimit    string
	Env            json.RawMessage
	IngressHostTpl string
}
