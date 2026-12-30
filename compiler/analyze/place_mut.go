package analyze

import (
	"github.com/kkkunny/Sim/compiler/hir"
	"github.com/kkkunny/Sim/compiler/reader"
	"github.com/kkkunny/Sim/compiler/types"
)

type immutableFieldInfo struct {
	name string
	pos  reader.Position
}

type placeMutResult struct {
	mutable        bool
	root           *hir.Local
	rootGlobal     *hir.Global
	rootImmutable  bool
	immutableField *immutableFieldInfo
	sharedRef      bool
}

// placeMutability 判断 HIR place 是否可作为赋值/可变借用的目标，并区分不可变的原因：
// 根绑定不可变、字段未声明 mut、或经由共享引用访问。
func (a *Analyzer) placeMutability(expr hir.Expr) placeMutResult {
	switch e := expr.(type) {
	case *hir.CaptureRef:
		if e.Capture == nil || e.Capture.OriginLocal == nil {
			return placeMutResult{}
		}
		origin := e.Capture.OriginLocal
		if origin.Mutable {
			return placeMutResult{mutable: true, root: origin}
		}
		return placeMutResult{mutable: false, root: origin, rootImmutable: true}
	case *hir.LocalRef:
		if e.Local == nil {
			return placeMutResult{}
		}
		if e.Local.Mutable {
			return placeMutResult{mutable: true, root: e.Local}
		}
		return placeMutResult{mutable: false, root: e.Local, rootImmutable: true}
	case *hir.GlobalRef:
		global, ok := a.symbols.Global(e.Target)
		if !ok || global == nil {
			return placeMutResult{}
		}
		if global.Mutable {
			return placeMutResult{mutable: true, rootGlobal: global}
		}
		return placeMutResult{mutable: false, rootGlobal: global, rootImmutable: true}
	case *hir.FieldExpr:
		base := placeMutResult{}
		if ref, ok := e.BaseType.(*types.Ref); ok && e.AutoDeref {
			if !ref.Mutable {
				return placeMutResult{mutable: false, sharedRef: true}
			}
			// &mut T 自身携带可变访问权限，不要求引用绑定是 mut；
			// 局部引用与闭包捕获的可变引用都直接提供该权限。
			// 但若引用来自字段/元素，仍需该字段/元素所在的 place 可访问。
			switch e.Base.(type) {
			case *hir.LocalRef, *hir.CaptureRef:
				base = placeMutResult{mutable: true}
			default:
				base = a.placeMutability(e.Base)
				if !base.mutable {
					return placeMutResult{
						mutable: false, root: base.root,
						rootImmutable:  base.rootImmutable,
						immutableField: base.immutableField,
						sharedRef:      true,
					}
				}
			}
		} else {
			base = a.placeMutability(e.Base)
		}
		if base.sharedRef {
			return base
		}
		if base.rootImmutable || base.immutableField != nil {
			base.mutable = false
			return base
		}
		if !base.mutable {
			return base
		}
		baseType := e.BaseType
		if ref, ok := baseType.(*types.Ref); ok {
			baseType = ref.Elem
		}
		_, st, ok := types.AsStruct(baseType)
		if !ok || e.FieldIndex < 0 || e.FieldIndex >= len(st.Fields) {
			return placeMutResult{}
		}
		field := st.Fields[e.FieldIndex]
		if !field.Mutable {
			return placeMutResult{
				mutable: false,
				root:    base.root,
				immutableField: &immutableFieldInfo{
					name: field.Name,
					pos:  a.fieldPosOf(baseType, e.FieldIndex),
				},
			}
		}
		base.mutable = true
		return base
	case *hir.IndexExpr:
		base := a.placeMutability(e.Base)
		if base.sharedRef || base.rootImmutable || base.immutableField != nil {
			base.mutable = false
			return base
		}
		return base
	case *hir.DerefExpr:
		if e.Mutable {
			return placeMutResult{mutable: true}
		}
		return placeMutResult{mutable: false, sharedRef: true}
	default:
		return placeMutResult{}
	}
}

func (a *Analyzer) isMutableHIRPlace(expr hir.Expr) bool {
	return a.placeMutability(expr).mutable
}
