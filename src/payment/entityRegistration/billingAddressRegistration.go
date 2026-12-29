package registration

import (
	access "soli/formations/src/auth/access"
	"soli/formations/src/auth/access/rules"
	ems "soli/formations/src/entityManagement/entityManagementService"
	entityManagementInterfaces "soli/formations/src/entityManagement/interfaces"
	"soli/formations/src/payment/dto"
	"soli/formations/src/payment/models"
)

func RegisterBillingAddress(service *ems.EntityRegistrationService) {
	ems.RegisterTypedEntity[models.BillingAddress, dto.CreateBillingAddressInput, dto.UpdateBillingAddressInput, dto.BillingAddressOutput](
		service,
		"BillingAddress",
		entityManagementInterfaces.TypedEntityRegistration[models.BillingAddress, dto.CreateBillingAddressInput, dto.UpdateBillingAddressInput, dto.BillingAddressOutput]{
			Converters: entityManagementInterfaces.TypedEntityConverters[models.BillingAddress, dto.CreateBillingAddressInput, dto.UpdateBillingAddressInput, dto.BillingAddressOutput]{
				ModelToDto: func(address *models.BillingAddress) (dto.BillingAddressOutput, error) {
					return dto.BillingAddressOutput{
						ID:          address.ID,
						UserID:      address.UserID,
						Line1:       address.Line1,
						Line2:       address.Line2,
						City:        address.City,
						State:       address.State,
						PostalCode:  address.PostalCode,
						Country:     address.Country,
						CompanyName: address.CompanyName,
						Siret:       address.Siret,
						VatNumber:   address.VatNumber,
						IsDefault:   address.IsDefault,
						CreatedAt:   address.CreatedAt,
						UpdatedAt:   address.UpdatedAt,
					}, nil
				},
				DtoToModel: func(input dto.CreateBillingAddressInput) *models.BillingAddress {
					return &models.BillingAddress{
						Line1:       input.Line1,
						Line2:       input.Line2,
						City:        input.City,
						State:       input.State,
						PostalCode:  input.PostalCode,
						Country:     input.Country,
						CompanyName: input.CompanyName,
						Siret:       input.Siret,
						VatNumber:   input.VatNumber,
						IsDefault:   input.SetDefault,
					}
				},
				DtoToMap: nil,
			},
			Access: &access.EntityAccess{
				Read:  rules.Owner("UserID"),
				Write: rules.Owner("UserID"),
			},
			Doc: "A billing address of a user, with the company name, SIRET and VAT number its invoices carry.",
		},
	)
}
