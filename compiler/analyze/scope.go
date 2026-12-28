package analyze

import "github.com/kkkunny/Sim/compiler/hir"

type binding struct {
	local  *hir.Local
	owner  *hir.Function
	exempt bool
}

type localScope struct {
	parent   *localScope
	bindings map[string]*binding
	order    []*binding
}

func newLocalScope(parent *localScope) *localScope {
	return &localScope{
		parent:   parent,
		bindings: make(map[string]*binding),
	}
}

func (s *localScope) lookup(name string) (*binding, bool) {
	for scope := s; scope != nil; scope = scope.parent {
		if b, ok := scope.bindings[name]; ok {
			return b, true
		}
	}
	return nil, false
}
