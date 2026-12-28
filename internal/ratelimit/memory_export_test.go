//
//
// Tencent is pleased to support the open source community by making Tencent Cloud AIGate available.
//
// Copyright (C) 2026 Tencent.
// All rights reserved.
//
// If you have downloaded a copy of the Tencent Cloud AIGate source code from Tencent,
// please note that Tencent Cloud AIGate source code is licensed under the Apache 2.0 License,
// A copy of the Apache 2.0 License is included in this file.
//
//

package ratelimit

// MemoryBucketCountForTest 返回进程内限流器当前桶数量，供同包外部测试断言有界回收使用。
func MemoryBucketCountForTest(lim Limiter) int {
	m, ok := lim.(*memoryLimiter)
	if !ok {
		return -1
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.buckets)
}

// MemoryBucketLimitForTest 返回桶数量硬上限，供测试构造边界场景使用。
func MemoryBucketLimitForTest() int {
	return memoryBucketLimit
}
