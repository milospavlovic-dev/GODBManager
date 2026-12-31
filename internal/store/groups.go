package store

import (
	"slices"

	"godbmanager/internal/auth"
	"godbmanager/internal/cluster"
)

// GroupCare is what GODBManager does by itself for an availability group,
// and how it gets to its cluster (ADR-0025).
type GroupCare struct {
	Owner  string `json:"owner"`
	ID     string `json:"id"` // of the group, in SQL Server
	Name   string `json:"name"`
	Repair bool   `json:"repair"` // stuck secondaries
	// Profiles are the connections to its servers, for the repair.
	Profiles []string       `json:"profiles,omitempty"`
	Nodes    []cluster.Node `json:"nodes,omitempty"`
}

// Groups lists the groups of all owners.
func (s *Store) Groups() []GroupCare {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.data.Groups)
}

// Group returns what is saved for a group; an empty one when nothing is.
func (s *Store) Group(owner, id string) GroupCare {
	for _, g := range s.Groups() {
		if g.Owner == owner && g.ID == id {
			return g
		}
	}
	return GroupCare{Owner: owner, ID: id}
}

// ChangeGroup changes what is saved for a group.
func (s *Store) ChangeGroup(owner, id string, change func(*GroupCare)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.data.Groups
	list := slices.Clone(old)
	i := slices.IndexFunc(list, func(g GroupCare) bool { return g.Owner == owner && g.ID == id })
	if i < 0 {
		list = append(list, GroupCare{Owner: owner, ID: id})
		i = len(list) - 1
	}
	change(&list[i])
	list[i].Owner, list[i].ID = owner, id
	if !list[i].Repair && len(list[i].Nodes) == 0 {
		list = slices.Delete(list, i, i+1)
	}
	s.data.Groups = list
	if err := s.saveLocked(); err != nil {
		s.data.Groups = old
		return err
	}
	return nil
}

// sshOwner binds the ciphertext of the key; no profile has this id.
var sshOwner = auth.Owner{ID: "\x00ssh"}

// SSHKey returns the private key for the clusters, made when it is first needed.
func (s *Store) SSHKey() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.SSHKey) > 0 {
		return s.open(sshOwner, "key", s.data.SSHKey)
	}
	key, err := cluster.NewKey()
	if err != nil {
		return "", err
	}
	s.data.SSHKey = s.seal(sshOwner, "key", key)
	if err := s.saveLocked(); err != nil {
		s.data.SSHKey = nil
		return "", err
	}
	return key, nil
}
