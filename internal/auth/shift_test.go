package auth

import (
	"errors"
	"math"
	"testing"
)

func TestValidateOpenShiftEnforcesOwnerCashierDuty(t *testing.T) {
	kasir := User{ID: 2, Name: "Nadya", Role: RoleKasir}
	pemilik := User{ID: 1, Name: "Pemilik", Role: RolePemilik}
	staf := User{ID: 3, Name: "Fachreza", Role: RoleStaf}

	if err := ValidateOpenShift(kasir, 100000, false); err != nil {
		t.Fatalf("kasir open shift failed: %v", err)
	}
	if err := ValidateOpenShift(pemilik, 100000, false); !errors.Is(err, ErrOwnerDutyRequired) {
		t.Fatalf("pemilik without cashier duty = %v, want ErrOwnerDutyRequired", err)
	}
	if err := ValidateOpenShift(pemilik, 100000, true); err != nil {
		t.Fatalf("pemilik acting as cashier failed: %v", err)
	}
	if err := ValidateOpenShift(staf, 0, true); !errors.Is(err, ErrShiftOwnership) {
		t.Fatalf("staf open shift = %v, want ErrShiftOwnership", err)
	}
	if err := ValidateOpenShift(kasir, -1, true); !errors.Is(err, ErrInvalidCashAmount) {
		t.Fatalf("negative saldo_awal = %v, want ErrInvalidCashAmount", err)
	}
	if err := ValidateOpenShift(kasir, math.MaxInt32+1, true); !errors.Is(err, ErrInvalidCashAmount) {
		t.Fatalf("overflow saldo_awal = %v, want ErrInvalidCashAmount", err)
	}
}
