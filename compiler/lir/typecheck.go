package lir

import (
	"fmt"

	"github.com/kkkunny/Sim/compiler/types"
)

type typeCheckKey struct {
	typ       types.Type
	allowUnit bool
}

// typeChecker 在一次验证调用内记忆化已完整验证的类型节点。
// 类型图常含共享 DAG 与递归环：checked 避免共享节点被重复展开，
// active 记录当前遍历路径以跳过回边，避免指数级遍历与无限递归。
type typeChecker struct {
	tctx    *types.Context
	checked map[typeCheckKey]bool
	active  map[typeCheckKey]bool
}

func newTypeChecker(tctx *types.Context) *typeChecker {
	return &typeChecker{
		tctx:    tctx,
		checked: make(map[typeCheckKey]bool),
		active:  make(map[typeCheckKey]bool),
	}
}

func (c *typeChecker) isOpaque(n *types.Nominal) bool {
	return n != nil && c.tctx != nil && c.tctx.IsOpaque(n)
}

// validate 检查类型图是否全部具象、可存储且没有 nil/typed-nil 子槽。
// allowUnit 仅允许根节点（或经由名义底层继承、函数返回边）为 unit/never，
// 与语义验证 verifyType / verifyTypeAllowUnit 保持一致。
func (c *typeChecker) validate(typ types.Type, allowUnit bool) error {
	if isNilLIRType(typ) {
		return fmt.Errorf("nil type")
	}
	key := typeCheckKey{typ: typ, allowUnit: allowUnit}
	if c.checked[key] || c.active[key] {
		return nil
	}
	c.active[key] = true
	defer delete(c.active, key)

	if err := verifyTypeChildrenNonNil(typ); err != nil {
		return err
	}
	_, isUnit := typ.(types.Unit)
	if isUnit || types.IsNever(typ) {
		if allowUnit {
			c.checked[key] = true
			return nil
		}
		return fmt.Errorf("type %s is not storable in LIR (non-storable type)", typ)
	}
	switch typ := typ.(type) {
	case types.Self, *types.Projection:
		return fmt.Errorf("abstract type %s in LIR", typ)
	case types.MetaType:
		return fmt.Errorf("compile-time type %s in LIR", typ)
	case *types.Nominal:
		if typ.PackagePath == "" && typ.Name == "" {
			return fmt.Errorf("nominal type without identity")
		}
	}

	var childErr error
	types.VisitChildren(typ, func(child types.TypeChild) bool {
		if child.Edge == types.EdgeNominalUnderlying {
			if nominal, ok := typ.(*types.Nominal); ok && c.isOpaque(nominal) {
				return true
			}
		}
		childAllow := false
		switch child.Edge {
		case types.EdgeNominalUnderlying:
			childAllow = allowUnit
		case types.EdgeFunctionResult:
			childAllow = true
		}
		if err := c.validate(child.Type, childAllow); err != nil {
			childErr = err
			return false
		}
		return true
	})
	if childErr != nil {
		return childErr
	}
	if nominal, ok := typ.(*types.Nominal); ok && nominal.Underlying == nil && !c.isOpaque(nominal) {
		return fmt.Errorf("nominal type %s has no underlying type", nominal)
	}
	c.checked[key] = true
	return nil
}

func (c *typeChecker) slot(what string, typ types.Type, allowUnit bool) error {
	if isNilLIRType(typ) {
		return fmt.Errorf("%s has nil type", what)
	}
	if err := c.validate(typ, allowUnit); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}
