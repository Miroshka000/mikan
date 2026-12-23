package v3host

import (
	"encoding/json"
	"errors"
)

// parseStops reads the marks of stops.json by installation. A mark that does not read is one all the
// same, with nothing known of it but that the host holds the installation stopped: passed over, it
// would let a process the admin stopped on the server go on.
func parseStops(data []byte) (map[string]Stop, []fault, error) {
	var file Stops
	if err := decode(data, StopsMaxBytes, &file); err != nil {
		return nil, nil, err
	}
	if err := checkFormat(file.Format); err != nil {
		return nil, nil, err
	}
	marks := make(map[string]Stop, len(file.Stops))
	var faults []fault
	for iid, raw := range file.Stops {
		var mark Stop
		err := json.Unmarshal(raw, &mark)
		if err == nil && mark.ID == "" {
			err = errors.New("the mark has no id")
		}
		if err != nil {
			mark, faults = Stop{}, append(faults, fault{iid, err})
		}
		marks[iid] = mark
	}
	return marks, faults, nil
}
