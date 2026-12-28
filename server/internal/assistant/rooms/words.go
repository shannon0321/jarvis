package rooms

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// The handshake's derivations. The caller commits to its nonce before it sees the host's, so nobody in between can
// pick nonces that make two links show the same words.

// commitment is what the caller sends first: the hash of its nonce.
func commitment(nonce []byte) string {
	sum := sha256.Sum256(nonce)
	return hex.EncodeToString(sum[:])
}

// secrets are what both sides of a handshake then share: the key every later call shows, and the four words the two
// owners compare.
func secrets(hostNonce, callerNonce []byte, room, hostSide, callerSide string) (key string, words []string) {
	mac := func(message ...string) []byte {
		h := hmac.New(sha256.New, append(append([]byte{}, hostNonce...), callerNonce...))
		for _, m := range message {
			h.Write([]byte(m))
		}
		return h.Sum(nil)
	}
	for _, b := range mac("words", room, hostSide, callerSide)[:4] {
		words = append(words, wordList[b])
	}
	return hex.EncodeToString(mac("key", room)), words
}

// wordList has 256 short words that are easy to say and to hear apart, so that a byte is a word.
var wordList = strings.Fields(`
	acid acorn actor album almond amber anchor angel ankle anvil apple apron arrow atlas attic autumn
	bacon badge bamboo banjo barn basil basket beach beaver bench berry birch biscuit bison blanket boat
	bonus book boot bottle bowl brain brass bread brick bridge broom bubble bucket bugle butter button
	cabin cactus camel camera canal candle canoe canyon carbon cargo carpet carrot castle cedar cello chain
	chalk cheese cherry chess chimney cider circus city cliff clock cloud clover coach cobra cocoa coconut
	coffee comet compass cookie copper coral cotton cougar crab cradle crane crater crayon cricket crown crystal
	cube curtain cushion daisy dawn delta denim desert diamond diary diesel dolphin domino donkey door dragon
	drawer drum duck dune eagle echo eel egg elbow elm ember emerald engine envelope falcon feather
	fence ferry fiddle fig flag flame flute forest fossil fountain fox frost galaxy garden garlic gecko
	ginger giraffe glacier globe glove goat gold goose gorilla grape gravel guitar hammer harbor harp hazel
	hedge helmet heron hill honey hood hornet horse igloo island ivory ivy jacket jaguar jasmine jelly
	jigsaw jungle kayak kettle keyboard kite kiwi koala ladder lagoon lamp lantern laptop lava lemon leopard
	lettuce lilac lime lion lizard lobster locket lotus lunar magnet mango maple marble market meadow medal
	melon meteor mint mirror monkey moon moss motor muffin mural museum mustard napkin nectar needle nest
	nickel noodle nutmeg oak oasis ocean octopus olive onion opera orange orbit orchid otter oven owl
	oyster paddle palm panda panther paper parade parrot pasta peach peanut pebble pelican pencil penguin pepper`)
