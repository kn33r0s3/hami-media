# NACK retransmission test

`TestLocalSFURoutesAuthorizedStreamsAndRTCP` verifies retransmission
after genuine packet loss while leaving SRTP replay protection enabled.
The test uses the existing per-viewer fault injector to drop the first
egress write for each viewer once. Subsequent packets expose the gap,
the viewer sends an RTCP NACK, and the retransmission is accepted as a
first arrival rather than rejected as a replay.

The test also asserts that each configured injector dropped exactly one
packet, so a passing retransmission assertion cannot silently become a
no-loss path. The default Go test suite, race suite, CI workflow, and
release check all run this test with Pion's default SRTP replay protection.

The previous setup NACKed sequences the viewer had already received.
SRTP replay protection correctly discarded those duplicate retransmits;
that test setup, not the SFU retransmission path, caused the failure.
Replay protection remains enabled in production and in the test. The
separate `TestSRTPReplayProtectionAllowsLateMissingPacketAndRejectsDuplicate`
test exercises the SRTP replay window directly: it accepts an unseen packet
arriving out of sequence after a gap, then rejects a second copy of that
packet. There is no replay-disabled build tag.
