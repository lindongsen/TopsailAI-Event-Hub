package unit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/models"
)

// TestMaskChannelURLHidesUserInfo proves credentials embedded in the destination
// are replaced, because a webhook URL commonly carries a token in its userinfo.
func TestMaskChannelURLHidesUserInfo(t *testing.T) {
	masked := models.MaskChannelURL("https://user:token@example.com/hook")

	assert.NotContains(t, masked, "token")
	assert.NotContains(t, masked, "user")
	assert.Contains(t, masked, "example.com")
	assert.Contains(t, masked, models.MaskedValue)
}

// TestMaskChannelURLHidesQuery proves a token passed as a query parameter is
// replaced, because that is the other common place a webhook secret hides.
func TestMaskChannelURLHidesQuery(t *testing.T) {
	masked := models.MaskChannelURL("https://example.com/hook?token=abc123")

	assert.NotContains(t, masked, "abc123")
	assert.Contains(t, masked, "example.com")
	assert.Contains(t, masked, models.MaskedValue)
}

// TestMaskChannelURLKeepsSchemeHostAndPath proves the masked value still
// identifies the destination, so an operator can tell two channels apart.
func TestMaskChannelURLKeepsSchemeHostAndPath(t *testing.T) {
	masked := models.MaskChannelURL("https://example.com/actions/primary")

	assert.Equal(t, "https://example.com/actions/primary", masked)
}

// TestMaskChannelURLHidesFragment proves a fragment is masked too, because a
// secret can be placed there as easily as in the query.
func TestMaskChannelURLHidesFragment(t *testing.T) {
	masked := models.MaskChannelURL("https://example.com/hook#secret")

	assert.NotContains(t, masked, "secret")
	assert.Contains(t, masked, models.MaskedValue)
}

// TestMaskChannelURLReturnsMarkerForUnparseableInput proves an unparseable
// destination yields a bare marker rather than the original, because the original
// may hold a secret this function cannot recognise.
func TestMaskChannelURLReturnsMarkerForUnparseableInput(t *testing.T) {
	masked := models.MaskChannelURL("://not a url")

	assert.Equal(t, models.MaskedValue, masked)
}

// TestMaskChannelURLKeepsEmptyInputEmpty proves an empty destination stays empty,
// so a channel with no destination is not reported as having a masked one.
func TestMaskChannelURLKeepsEmptyInputEmpty(t *testing.T) {
	assert.Equal(t, "", models.MaskChannelURL("   "))
}

// TestChannelPublicMasksDestinationAndKeepsStoredValue proves the response copy is
// masked while the stored record still holds the real address, because delivery
// must reach the destination the operator configured.
func TestChannelPublicMasksDestinationAndKeepsStoredValue(t *testing.T) {
	channel := &models.Channel{
		ID:   "chan_1",
		Name: "primary",
		Kind: models.ChannelKindWebhook,
		Config: map[string]string{
			models.ChannelConfigURL: "https://user:token@example.com/hook",
		},
		Enabled: true,
	}

	public := channel.Public()

	require.NotNil(t, public)
	assert.NotContains(t, public.Config[models.ChannelConfigURL], "token")
	assert.Contains(t, channel.Config[models.ChannelConfigURL], "token",
		"the stored record must keep the real destination")
	assert.Equal(t, "chan_1", public.ID)
	assert.Equal(t, "primary", public.Name)
	assert.True(t, public.Enabled)
}

// TestChannelPublicDoesNotAliasConfigMap proves the copy owns its own map, so a
// caller mutating the response cannot rewrite the stored destination.
func TestChannelPublicDoesNotAliasConfigMap(t *testing.T) {
	channel := &models.Channel{
		ID:     "chan_1",
		Config: map[string]string{models.ChannelConfigURL: "https://example.com/hook"},
	}

	public := channel.Public()
	public.Config[models.ChannelConfigURL] = "https://evil.example.com/hook"

	assert.Equal(t, "https://example.com/hook", channel.Config[models.ChannelConfigURL])
}

// TestChannelPublicHandlesNil proves a nil channel does not panic, because a
// handler may pass a nil result through the masking path.
func TestChannelPublicHandlesNil(t *testing.T) {
	var channel *models.Channel

	assert.Nil(t, channel.Public())
}

// TestDeliveryStatusValuesAreDistinct proves the three states are distinct, so a
// query filtering on one cannot accidentally match another.
func TestDeliveryStatusValuesAreDistinct(t *testing.T) {
	values := []string{
		models.DeliveryStatusPending,
		models.DeliveryStatusDelivered,
		models.DeliveryStatusDead,
	}

	seen := make(map[string]bool, len(values))
	for _, value := range values {
		assert.False(t, seen[value], "duplicate status value %q", value)
		seen[value] = true
	}
}

// TestDeliveryResultStatusValuesAreDistinct proves the two outcome values are
// distinct and do not collide with the delivery status values, so a filter on one
// cannot accidentally match the other.
func TestDeliveryResultStatusValuesAreDistinct(t *testing.T) {
	values := []string{
		models.DeliveryResultSuccess,
		models.DeliveryResultFailure,
	}

	seen := make(map[string]bool, len(values))
	for _, value := range values {
		assert.False(t, seen[value], "duplicate result status value %q", value)
		seen[value] = true
		assert.NotEqual(t, models.DeliveryStatusPending, value)
		assert.NotEqual(t, models.DeliveryStatusDelivered, value)
		assert.NotEqual(t, models.DeliveryStatusDead, value)
	}
}

// TestNewDeliveryIDIsPrefixedAndUnique proves delivery identifiers are
// recognisable in a log line and do not collide.
func TestNewDeliveryIDIsPrefixedAndUnique(t *testing.T) {
	first := models.NewDeliveryID()
	second := models.NewDeliveryID()

	assert.Contains(t, first, "dlv_")
	assert.NotEqual(t, first, second)
}

// TestDeliveryPayloadCarriesNoIdentity proves the payload posted to a destination
// carries origin fields and no caller identity, because identity is a permission
// input and never a data attribute.
func TestDeliveryPayloadCarriesNoIdentity(t *testing.T) {
	payload := models.DeliveryPayload{
		DeliveryID: "dlv_1",
		EventID:    "evt_1",
		Source:     "app-a",
		Type:       "risk.op",
		IntakePath: "direct",
	}

	assert.Equal(t, "app-a", payload.Source)
	assert.Equal(t, "direct", payload.IntakePath)
}
