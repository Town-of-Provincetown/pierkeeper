package api

import (
	"context"
	"errors"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

func (s *Server) CreateAdminVessel(ctx context.Context, req CreateAdminVesselRequestObject) (CreateAdminVesselResponseObject, error) {
	actor, ok := auth.IdentityFrom(ctx)
	if !ok {
		return CreateAdminVessel401Response{}, nil
	}
	if !actor.IsAdminHere() {
		return CreateAdminVessel403Response{}, nil
	}
	if req.Body == nil {
		return CreateAdminVessel400JSONResponse(apiError("Enter the customer and vessel details.", "customerUserId")), nil
	}
	b := req.Body
	unknown := b.OwnerUnknown != nil && *b.OwnerUnknown
	if (b.CustomerUserId == nil) != unknown {
		return CreateAdminVessel400JSONResponse(apiError("Choose a customer or select Owner unknown.", "customerUserId")), nil
	}
	input := VesselInput{VesselTypeId: b.VesselTypeId, Name: b.Name, LengthFt: b.LengthFt, Commercial: b.Commercial,
		InsurancePolicyId: b.InsurancePolicyId, FieldValues: b.FieldValues}
	v, err := s.vessels.CreateForAdmin(ctx, actor.TenantID, b.CustomerUserId, vesselActor(actor), buildVesselWrite(input))
	var invalid *vessels.ValidationError
	switch {
	case errors.Is(err, vessels.ErrCustomerUnavailable):
		return CreateAdminVessel400JSONResponse(apiError(err.Error(), "customerUserId")), nil
	case errors.Is(err, vessels.ErrVesselTypeUnknown):
		return CreateAdminVessel400JSONResponse(apiError("Choose an active vessel type at this municipality.", "vesselTypeId")), nil
	case errors.Is(err, vessels.ErrInsuranceRequired):
		return CreateAdminVessel400JSONResponse(apiError("An insurance policy is required for this vessel.", "insurance")), nil
	case errors.Is(err, vessels.ErrInvalidInsurance):
		return CreateAdminVessel400JSONResponse(apiError("Choose this customer's insurance from the available policies.", "insurance")), nil
	case errors.As(err, &invalid):
		return CreateAdminVessel400JSONResponse(apiError(invalid.Message, invalid.Field)), nil
	case err != nil:
		return nil, err
	}
	return CreateAdminVessel200JSONResponse(adminVesselToAPI(v)), nil
}
