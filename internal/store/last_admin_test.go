package store

import (
	"errors"
	"testing"
)

// An administrator who left can be deleted while another one works here:
// the account counted as the last administrator, though it was not one.
func TestDeleteAdministratorWhoLeft(t *testing.T) {
	s, _, _ := open(t)
	ids := map[string]int64{}
	for _, name := range []string{"ann", "bob"} {
		id, err := s.CreateUser(name, "correct horse battery "+name)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	if _, err := s.core.Exec(`UPDATE users SET disabled=1 WHERE id=?`, ids["bob"]); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ids["ann"]); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("the one administrator who works here: %v", err)
	}
	if err := s.DeleteUser(ids["bob"]); err != nil {
		t.Errorf("the one who left: %v", err)
	}
}
