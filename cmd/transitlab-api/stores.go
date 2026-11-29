package main

import "transitlab/internal/memstore"

// memoryStores возвращает хранилища процесса без базы данных: хранилища
// ядра по умолчанию (nil - память ядра), наряд в памяти, общий для ядра и
// загрузки файла наряда, и реестр политик в памяти процесса.
func memoryStores() storeSet {
	return storeSet{
		Assignments: memstore.NewAssignments(nil),
		Policies:    memstore.NewPolicies(nil),
		Close:       func() {},
		Kind:        "memory",
	}
}
