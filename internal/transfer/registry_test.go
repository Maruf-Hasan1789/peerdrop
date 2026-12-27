package transfer

import (
	"fmt"
	"sync"
	"testing"
)

func TestRegistryConcurrentUse(t *testing.T) {
	r := NewRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				id := fmt.Sprintf("root-%d-%d", i, j)
				r.AddTransferredFile("peer", "t", id, id, Pending, 0, 10, Incoming)
				r.UpdateTransferRegistryStatusByRootId(id, InProgress)
				for _, tr := range r.GetAllTransfersByPeerId("peer") {
					_ = tr.Status
				}
				r.RemoveFileRegistryUponCompletion("peer", id)
			}
		}(i)
	}
	wg.Wait()
}

func TestUpdateUnknownRootIsIgnored(t *testing.T) {
	r := NewRegistry()
	r.UpdateTransferRegistryStatusByRootId("missing", Completed) // used to panic
	if _, ok := r.GetTransferRegistryByRootId("missing"); ok {
		t.Error("unknown root reported as present")
	}
}

func TestGetAllReturnsCopies(t *testing.T) {
	r := NewRegistry()
	r.AddTransferredFile("peer", "t", "root", "a.txt", Pending, 0, 10, Incoming)
	list := r.GetAllTransfersByPeerId("peer")
	list[0].Status = Failed
	if got, _ := r.GetTransferRegistryByRootId("root"); got.Status != Pending {
		t.Errorf("caller changed the registry through the returned slice")
	}
}
