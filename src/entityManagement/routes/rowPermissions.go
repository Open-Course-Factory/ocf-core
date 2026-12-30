package controller

import (
	"fmt"
	"reflect"

	"github.com/gin-gonic/gin"

	"soli/formations/src/auth/access"
	ems "soli/formations/src/entityManagement/entityManagementService"
)

type permissionsHolder interface {
	SetPermissions(access.RowPermissions)
}

// fillRowPermissions sets the permissions of every DTO that embeds
// access.WithPermissions from the entity's declared Update and Delete rules:
// one Allows call per rule for the whole page. models[i] is the row dtos[i]
// was converted from. Entities without Access leave the field false.
func fillRowPermissions(entityName string, caller access.Caller, models, dtos []any) error {
	declared := ems.GlobalEntityRegistrationService.GetDeclaredAccess(entityName)
	if declared == nil || len(dtos) == 0 || !embedsRowPermissions(dtos[0]) {
		return nil
	}
	if len(models) != len(dtos) {
		return fmt.Errorf("%s: %d rows for %d DTOs, cannot tell their permissions", entityName, len(models), len(dtos))
	}
	update, err := admitsEach(declared.RuleFor("PATCH"), caller, models)
	if err != nil {
		return err
	}
	remove, err := admitsEach(declared.RuleFor("DELETE"), caller, models)
	if err != nil {
		return err
	}
	for i := range dtos {
		dtos[i] = withRowPermissions(dtos[i], access.RowPermissions{Update: update[i], Delete: remove[i]})
	}
	return nil
}

// admitsEach answers a rule for each row; an operation without a rule is
// granted to no one.
func admitsEach(rule access.Rule, caller access.Caller, models []any) ([]bool, error) {
	if rule == nil {
		return make([]bool, len(models)), nil
	}
	allowed, err := access.Admits(rule, caller, models)
	if err == nil && len(allowed) != len(models) {
		err = fmt.Errorf("rule answered %d rows out of %d", len(allowed), len(models))
	}
	return allowed, err
}

var permissionsHolderType = reflect.TypeFor[permissionsHolder]()

// embedsRowPermissions reports whether an output DTO, held by value or by
// pointer, opted into access.WithPermissions.
func embedsRowPermissions(dto any) bool {
	dtoType := reflect.TypeOf(dto)
	return dtoType != nil && (dtoType.Implements(permissionsHolderType) || reflect.PointerTo(dtoType).Implements(permissionsHolderType))
}

// withRowPermissions returns the DTO with its permissions set. A DTO held by
// value is copied, since an interface holds an unaddressable value.
func withRowPermissions(dto any, permissions access.RowPermissions) any {
	if holder, ok := dto.(permissionsHolder); ok {
		holder.SetPermissions(permissions)
		return dto
	}
	copied := reflect.New(reflect.TypeOf(dto))
	copied.Elem().Set(reflect.ValueOf(dto))
	copied.Interface().(permissionsHolder).SetPermissions(permissions)
	return copied.Elem().Interface()
}

// modelRows flattens the repository's pages (slices of models) into pointers
// to each model, in the order the DTOs were converted.
func modelRows(pages []any) []any {
	var rows []any
	for _, page := range pages {
		slice := reflect.ValueOf(page)
		if slice.Kind() != reflect.Slice {
			continue
		}
		for i := 0; i < slice.Len(); i++ {
			rows = append(rows, slice.Index(i).Addr().Interface())
		}
	}
	return rows
}

// RowsWithPermissions is fillRowPermissions for the request's caller, for a
// custom route that answers a page of the entity's rows.
func RowsWithPermissions(ctx *gin.Context, entityName string, entities, dtos []any) error {
	return fillRowPermissions(entityName, callerOf(ctx), entities, dtos)
}

// RowWithPermissions is fillRowPermissions for one row and its DTO, for the
// request's caller: as GET /:id, create and archive answer, and as a custom
// route that answers one of the entity's rows must.
func RowWithPermissions(ctx *gin.Context, entityName string, entity, dto any) (any, error) {
	dtos := []any{dto}
	err := fillRowPermissions(entityName, callerOf(ctx), []any{entity}, dtos)
	return dtos[0], err
}
