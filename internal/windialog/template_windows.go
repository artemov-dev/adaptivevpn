package windialog

import (
	"encoding/binary"

	"golang.org/x/sys/windows"
)

const (
	TabStop    = 0x00010000
	EditEdge   = 0x00000200
	AutoScroll = 0x0080
	Button     = 0x0080
	Edit       = 0x0081
	Static     = 0x0082
)

type Item struct {
	ID, Class           uint16
	Extended, Style     uint32
	X, Y, Width, Height uint16
	Text                string
}

// Template builds a standard dialog template. Dimensions are in dialog units.
func Template(title string, width, height uint16, items []Item) []byte {
	const style = 0x80c808c0 // WS_POPUP | WS_CAPTION | WS_SYSMENU | DS_CENTER | DS_SETFONT | DS_MODALFRAME
	const visibleChild = 0x50000000
	var template dialogTemplate
	template.dword(style)
	template.dword(0)
	template.words(uint16(len(items)), 0, 0, width, height, 0, 0)
	template.string(title)
	template.words(9)
	template.string("Segoe UI")
	for _, item := range items {
		if len(template)%4 != 0 {
			template.words(0)
		}
		template.dword(visibleChild | item.Style)
		template.dword(item.Extended)
		template.words(item.X, item.Y, item.Width, item.Height, item.ID, 0xffff, item.Class)
		template.string(item.Text)
		template.words(0)
	}
	return template
}

type dialogTemplate []byte

func (t *dialogTemplate) dword(value uint32) {
	*t = binary.LittleEndian.AppendUint32(*t, value)
}

func (t *dialogTemplate) words(values ...uint16) {
	for _, value := range values {
		*t = binary.LittleEndian.AppendUint16(*t, value)
	}
}

func (t *dialogTemplate) string(value string) {
	t.words(windows.StringToUTF16(value)...)
}
