package program

import (
	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/types"
)

// IsOptional reports an input that may be left out because its type is T?, however that is written: a type
// name for T? counts too.
func (p *Program) IsOptional(f ast.Field) bool {
	t, err := types.FromAST(f.Type, p.Types)
	if err != nil {
		return false
	}
	_, ok := t.(*types.Optional)
	return ok
}
