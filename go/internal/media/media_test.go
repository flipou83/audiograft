package media

import "testing"

func TestDTSCoreFromPacketDump(t *testing.T) {
	core := `{"packets":[{"data":"00000000: 7ffe 8001 fcfc 0010 ab12 3344 5566 7788  ..........3DUfw.\n"}]}`
	noCore := `{"packets":[{"data":"00000000: 6458 2025 0001 0010 ab12 3344 5566 7788  dX %......3DUfw.\n"}]}`
	if !coreFromPacketDump(core) || coreFromPacketDump(noCore) || !coreFromPacketDump(`{"packets":[]}`) {
		t.Fatal("core detection")
	}
	tr := AudioTrack{Cls: "dtshd_ma", NoCore: true}
	if tr.HasFeature("lossy") || !(AudioTrack{Cls: "dtshd_ma"}).HasFeature("lossy") {
		t.Fatal("feature")
	}
}

func TestRicherTrackCarriesThePlainerOne(t *testing.T) {
	atmos := AudioTrack{Cls: "ddp_atmos"}
	x := AudioTrack{Cls: "dts_x"}
	if !atmos.HasFeature("ddp") || !atmos.HasFeature("lossy") || !x.HasFeature("dtshd_ma") || !x.HasFeature("lossy") {
		t.Fatal("DD+ Atmos must count as DD+, and DTS:X as DTS-HD MA with its core")
	}
	if (AudioTrack{Cls: "ddp"}).HasFeature("atmos") {
		t.Fatal("plain DD+ is not Atmos")
	}
}
