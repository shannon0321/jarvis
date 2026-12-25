// Package taskinput reads the runtime's send contract.
package taskinput

// SendModelSettings reads the advertised driver contract. A legacy adapter can declare its known behavior
// while older installations still lack this capability field.
func SendModelSettings(advertised *bool, legacy bool) bool {
	if advertised != nil {
		return *advertised
	}
	return legacy
}
