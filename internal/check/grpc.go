package check

import (
	"github.com/toxice/actum/internal/ast"
	"github.com/toxice/actum/internal/grpcschema"
)

// grpc checks what the text of a GRPC step already says (design 5.11). It opens no connection.
func (c *checker) grpc(s *ast.Step, pos []ast.Expr, e env) {
	str, ok := pos[0].(*ast.Str)
	if !ok {
		return
	}
	text, whole := literal(str)
	if !whole {
		return
	}
	if _, err := grpcschema.ParseTarget(text); err != nil {
		c.add(str.Pos, err.Code, err.Message, err.Fix)
	}
}
