package printersim

import "io"

// Bambu records sequential SDK submissions without opening MQTT or FTP sockets.
// Set Err to simulate loss of confirmation after the reader was consumed.
type Bambu struct {
	Calls          int
	Err            error
	Filename       string
	Plate          any
	AMS, Calibrate bool
	Slots          []int
	Bed            string
	Data           []byte
}

func (b *Bambu) SubmitPrintJob(r io.Reader, name string, plate any, ams bool, slots []int, calibrate bool, bed string) (string, error) {
	b.Calls++
	b.Filename, b.Plate, b.AMS, b.Calibrate, b.Bed = name, plate, ams, calibrate, bed
	b.Slots = append([]int(nil), slots...)
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	b.Data = data
	return name, b.Err
}
