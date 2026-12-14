package main

// 密码推导的固定结果（发布后永久不改）
var lockedVectors = map[string]Cred{
	"anytls-443":  {Name: "anytls-443", Password: "i6N7eAANE5J1ikGS"},
	"reality-443": {Name: "reality-443", UUID: "a6ac2f6c-743e-4803-b001-305b07e00901"},
	"tuic-443":    {Name: "tuic-443", UUID: "ce58d8e2-e5e0-42b7-946b-6198ab072af7", Password: "HkZW9g0gc1r9D0cG"},
	"ss-80":       {Name: "ss-80", Password: "OLp1yaU557Z6oHWIs9ncIA=="},
}
