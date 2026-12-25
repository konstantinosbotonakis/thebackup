package clone

import (
	"thebackup/internal/groups"
)

func Destination(g groups.GroupJob) (clonePeer, error) {
	if g.Clone == nil || !g.ValidClone() {
		return clonePeer{}, groups.CloneInvalid
	}
	p, err := peerFor(g.Clone.Peer)
	if err != nil || p.Version != g.Clone.Version || g.Clone.Refresh && !p.Refresh {
		return clonePeer{}, groups.CloneChanged
	}
	return p, nil
}
