package nodeproto

// MainBoard: the node puts assistant.context's board, the main conversation's model-only board of open work, into the
// message it sends and confirms its receipt (item_id "board") with the others. Only then does the manager send the
// board, which replaces the [Tasks Watch] line; a node without it keeps that line on the owner's messages.
const MainBoard = "main_board_v1"

func init() { Announced = append(Announced, MainBoard) }
