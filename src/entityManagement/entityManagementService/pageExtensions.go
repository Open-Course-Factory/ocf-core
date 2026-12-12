package services

import (
	"fmt"

	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"

	"github.com/gin-gonic/gin"
)

// ComputedFields is a registration's Computed with the output type erased, so
// the generic GET handlers can run it on their []any of DTOs.
type ComputedFields func(c *gin.Context, dtos []any) error

func registerPageExtensions[M entityManagementInterfaces.EntityModel, C any, E any, O any](
	service *EntityRegistrationService,
	name string,
	reg entityManagementInterfaces.TypedEntityRegistration[M, C, E, O],
) {
	if reg.Computed != nil {
		service.computed[name] = eraseComputed(name, reg.Computed)
	}
	for param, filter := range reg.Filters {
		if filter.Scope == nil {
			panic(fmt.Sprintf("entity %s: filter %q has no Scope", name, param))
		}
	}
	if len(reg.Filters) > 0 {
		service.filters[name] = reg.Filters
	}
}

// eraseComputed hands computed pointers to the DTOs and writes the changed
// values back into dtos.
func eraseComputed[O any](name string, computed func(*gin.Context, []*O) error) ComputedFields {
	return func(c *gin.Context, dtos []any) error {
		if len(dtos) == 0 {
			return nil
		}
		items := make([]*O, len(dtos))
		for i, dto := range dtos {
			item, ok := dto.(O)
			if !ok {
				return fmt.Errorf("%s computed fields: DTO is %T, want %T", name, dto, item)
			}
			items[i] = &item
		}
		if err := computed(c, items); err != nil {
			return err
		}
		for i, item := range items {
			dtos[i] = *item
		}
		return nil
	}
}

// GetComputed returns the named entity's computed fields, if it declares any.
func (s *EntityRegistrationService) GetComputed(name string) (ComputedFields, bool) {
	computed, ok := s.computed[name]
	return computed, ok
}

// GetFilters returns the list filters the named entity declares, by query
// parameter name.
func (s *EntityRegistrationService) GetFilters(name string) map[string]entityManagementInterfaces.Filter {
	return s.filters[name]
}

// GetAllFilters returns every entity's declared list filters, by entity name.
func (s *EntityRegistrationService) GetAllFilters() map[string]map[string]entityManagementInterfaces.Filter {
	return s.filters
}
