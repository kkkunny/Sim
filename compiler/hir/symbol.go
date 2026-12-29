package hir

// SymbolKey 是跨包/跨阶段的稳定符号名：包路径 + 包内名字。
type SymbolKey struct {
	PackagePath string
	Name        string
}

func (k SymbolKey) String() string {
	if k.PackagePath == "" {
		return k.Name
	}
	return k.PackagePath + "::" + k.Name
}

func (k SymbolKey) IsZero() bool {
	return k.PackagePath == "" && k.Name == ""
}

// TraitKey 是 trait 的稳定身份；Builtin 区分编译器内建 trait 与用户同名声明。
type TraitKey struct {
	PackagePath string
	Name        string
	Builtin     bool
}

func (k TraitKey) String() string {
	if k.PackagePath == "" {
		return k.Name
	}
	return k.PackagePath + "::" + k.Name
}

func (k TraitKey) IsZero() bool {
	return k.PackagePath == "" && k.Name == "" && !k.Builtin
}

// SymbolTable 是程序级符号索引，后端的符号引用都经由这里解析。
type SymbolTable struct {
	functions map[SymbolKey]*Function
	consts    map[SymbolKey]*Const
	globals   map[SymbolKey]*Global
	types     map[SymbolKey]*TypeDecl
	traits    map[TraitKey]*Trait
}

func NewSymbolTable() *SymbolTable {
	return &SymbolTable{
		functions: make(map[SymbolKey]*Function),
		consts:    make(map[SymbolKey]*Const),
		globals:   make(map[SymbolKey]*Global),
		types:     make(map[SymbolKey]*TypeDecl),
		traits:    make(map[TraitKey]*Trait),
	}
}

// RegisterPackage 将包内全部顶层声明与隐藏函数登记到符号表。
func (t *SymbolTable) RegisterPackage(pkg *Package) {
	if t == nil || pkg == nil {
		return
	}
	for _, fn := range pkg.Functions {
		t.AddFunction(fn)
	}
	for _, fn := range pkg.HiddenFunctions {
		t.AddFunction(fn)
	}
	for _, c := range pkg.Consts {
		t.AddConst(c)
	}
	for _, g := range pkg.Globals {
		t.AddGlobal(g)
	}
	for _, td := range pkg.Types {
		t.AddType(td)
	}
	for _, tr := range pkg.Traits {
		t.AddTrait(tr)
	}
}

func (t *SymbolTable) AddFunction(fn *Function) {
	if t == nil || fn == nil {
		return
	}
	t.functions[fn.Key()] = fn
}

func (t *SymbolTable) AddConst(c *Const) {
	if t == nil || c == nil {
		return
	}
	t.consts[c.Key()] = c
}

func (t *SymbolTable) AddGlobal(g *Global) {
	if t == nil || g == nil {
		return
	}
	t.globals[g.Key()] = g
}

func (t *SymbolTable) AddType(td *TypeDecl) {
	if t == nil || td == nil {
		return
	}
	t.types[td.Key()] = td
}

func (t *SymbolTable) AddTrait(tr *Trait) {
	if t == nil || tr == nil {
		return
	}
	t.traits[tr.Key()] = tr
}

func (t *SymbolTable) Function(key SymbolKey) (*Function, bool) {
	if t == nil {
		return nil, false
	}
	v, ok := t.functions[key]
	return v, ok
}

func (t *SymbolTable) Const(key SymbolKey) (*Const, bool) {
	if t == nil {
		return nil, false
	}
	v, ok := t.consts[key]
	return v, ok
}

func (t *SymbolTable) Global(key SymbolKey) (*Global, bool) {
	if t == nil {
		return nil, false
	}
	v, ok := t.globals[key]
	return v, ok
}

func (t *SymbolTable) Type(key SymbolKey) (*TypeDecl, bool) {
	if t == nil {
		return nil, false
	}
	v, ok := t.types[key]
	return v, ok
}

func (t *SymbolTable) Trait(key TraitKey) (*Trait, bool) {
	if t == nil {
		return nil, false
	}
	v, ok := t.traits[key]
	return v, ok
}
