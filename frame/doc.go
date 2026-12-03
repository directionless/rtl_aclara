// Package frame turns the bits of an Aclara STAR MTU burst into a message.
//
// It knows nothing about radios or samples: bits in, fields out.
//
// None of this comes from a specification. The 0x41 layout was worked out
// from about 225 messages from 67 meters, and the 0x49 layout from 183
// messages from 50 MTUs on another utility's meters. "Verified" below means
// it held on every message with a good CRC, or was checked against a
// meter's label and dial. "Inferred" means it fits everything seen and is
// explained after the tables. "Unknown" means just that.
//
// The code follows the same split: frame.go has what every message shares,
// reading41.go and reading49.go one reading layout each.
//
// # On the air
//
// A burst is about 5 ms of bare carrier, about 94 alternating bits of
// preamble, the 16-bit sync word 1101001010110100, the message, and 28 more
// bits of unknown purpose. Every byte of the message is sent least
// significant bit first; this package turns each one round, and the offsets
// below count those bytes from the first after the sync word.
//
// The message ends in a CRC-16: polynomial 0x1021, initial value 0xFFFF, no
// final XOR, computed over the message's bits in the order they were sent
// (before turning the bytes round), and sent most significant bit first.
// Run over message and CRC together it gives zero. (Verified.)
//
// # Every message
//
//	0     0x0a, sometimes 0x2a                               unknown
//	1     the message type, see below                        verified
//	2     goes with the length, see below                    verified
//	3-6   MTU ID, little-endian, as printed on the label     verified
//
// The message types decoded are:
//
//	0x41  reading message, on F1
//	0x49  reading message, on F1
//	0x21  short message, on F2, 60 s after the reading message
//
// Others (0x4b, 0x4c, 0x50, 0x55 and 0x57 have been seen alongside 0x49)
// are reported as unknown, with their length found by trying the CRC.
//
// A reading message is 21 bytes plus byte 2 divided by 8, CRC included.
// On 0x41 byte 2 has been 0x10, 0x18, 0x20 or 0x28, for 23 to 26 bytes. On
// 0x49 it varies with the usage values (see below), and its low three bits
// are not always zero: 0x89 and 0xa1 have both been seen. They are dropped
// by the division, and what they mean is unknown. The short message has
// 0x40 there and is 13 bytes.
//
// # Which MTUs send which layout
//
// A layout is chosen by byte 1 alone, and each was worked out from one
// deployment. The models below are from MTU labels read there:
//
//	0x41  model 3321-012-DBW, "MTU, 2-WAY, ENCDR, 1P, EXT RNG, HRR",
//	      rev D17-18, firmware 43, FCC ID LLB09010B1W; label F1
//	      467.3625 MHz, F2 457.7125 MHz. About 67 meters in one
//	      neighbourhood, on one utility. Some of them send a second port,
//	      so not all can be this one-port ("1P") model.
//	0x21  from the 0x41 deployment, on its F2. Whether RF 3400 MTUs send
//	      one is not known.
//	0x49  model 3451-103-XBW "RF 3400", hardware L, firmware 01.06, FCC
//	      ID LLB2019006; label F1 457.0375 MHz. 50 MTUs in one
//	      neighbourhood on City of Austin Water meters, which sent no 0x41.
//
// The models of the other meters heard are not known: they are assumed to
// be like the one whose label was read, because their messages fit the
// same layout. Nothing says Aclara keeps byte 1 meaning one layout across
// its product lines, or that the register unit goes with the layout (more
// likely it is set by the meter the MTU is wired to). A message from another
// model that happens to share a type byte could decode as a reading with
// wrong values. The length rule and the CRC catch some of that; the check
// that catches the rest is the one the layouts were verified with: from
// consecutive messages of one register, the newest usage values should
// add up exactly to the change in the register. Report a deployment where
// that fails, with the MTU's label.
//
// # Reading message (0x41), sent on the label's F1 frequency
//
//	7-10  the meter's date and hour, or a count of seconds   inferred
//	11    0x3c on most meters, 0x97 on a few, 0x00 once      unknown
//	12    0xa0 to 0xbd, changing from message to message     unknown
//	13    bit 6: port; bits 2-3: reading bytes minus one     inferred
//	14..  the reading, little-endian, 1 to 4 bytes           verified
//	last 6 bytes before the CRC: eleven usage values         inferred
//
// Bytes 7-10, read as one big-endian number, hold six bits of year (from
// 2000), four of month, five of day, five of hour and twelve zero bits.
// The clock looks like UTC. A few MTUs have zeros in bytes 7-8 instead, and
// in bytes 9-10 a little-endian count of seconds since the reading was
// taken.
//
// Byte 13: an MTU with two registers sends two messages 60 s apart, the
// second with bit 6 set. With any of bits 0, 1, 4, 5 or 7 set (seen once,
// 0x11) the message is not a reading, and is reported as unknown.
//
// The usage values are four bits each, newest first, the low half of each
// byte before the high half. The twelfth half-byte is always zero. Each
// value is what the register counted in one hour, the newest hour ending at
// the meter's date and hour.
//
// The register on the meters seen counts cubic feet. That is a property of
// those meters, not of the layout.
//
// # Why the inferred 0x41 fields are believed
//
// A meter takes a reading every six hours and sends it once, at what looks
// like a random time in the six hours after. In all 131 pairs of
// consecutive messages from one register, the date stepped six hours, the
// usage list shifted six places, and the reading rose by exactly the sum of
// the six new values. Messages were heard zero to six hours after their
// date in 180 of 189 cases.
//
// The exceptions are meters whose clocks are wrong. Seven messages from
// five meters were heard before their own date, by up to three hours; a
// fixed error per meter explains each. So the date is the meter's opinion.
//
// The count of seconds was checked on two MTUs heard three times each: the
// time heard less the count gave times six hours apart to the second.
//
// Meters with 0x97 in byte 11 were heard up to 16 hours after their date
// and have usage values up to 15. What their values cover is unknown, so
// Hours leaves them alone.
//
// # Reading message (0x49), sent on the label's F1 frequency
//
// Seen from the RF 3400 deployment described above. Every message heard
// from it is 0x49 or a relative; none is 0x41, so the two layouts appear to
// be different generations rather than variants of one.
//
//	7-10  the meter's date and hour, as on 0x41                verified
//	11    0x3c                                                 unknown
//	12    high nibble 0x10 on a reading; low three bits are    verified
//	      the top of the usage width map
//	13    the low eight bits of the usage width map            verified
//	14-17 the register, little-endian, 32 bits, in             verified
//	      HUNDREDTHS OF A GALLON
//	18..  eleven hourly usage values, newest first, also in    verified
//	      hundredths of a gallon
//
// Byte 13 is NOT the 0x41 port-and-width byte. On 0x49 it is the width map
// described at usage49, and applying the 0x41 rule for it ("bits 0, 1, 4, 5
// or 7 set means this is not a reading") rejects ordinary messages: those
// bits are set whenever the corresponding hour needs the wider form. Where
// the port would be flagged, and whether these MTUs can have two registers
// at all, is not established; Port is always 1.
//
// Each usage value is three nibbles, or five where its width bit is set, so
// the message grows by one byte for every two wide hours. That is the whole
// of the length variation: 21 + byte 2 / 8 still gives the length.
//
// The 0x41 fallback of a count of seconds in bytes 9-10, when bytes 7-8 are
// zero, is applied to 0x49 too, carried over from 0x41 without being checked
// on 0x49.
//
// # Why the 0x49 fields are believed
//
// Across 183 messages from 50 MTUs in one neighbourhood, the length rule
// held on every message. For consecutive messages from one MTU whose dates
// were N hours apart, the N newest usage values summed to the difference of
// the two registers, as exact integer equality, in 88 of 88 pairs from 33
// MTUs. Decoding the same fields as fixed three-nibble runs gives 59 of 88.
//
// The unit and the register offset were checked against a meter's own
// mechanical dial and against the hourly consumption the utility publishes
// for that account: every hour of every message checked agreed with the
// utility to within its published rounding of 0.1 gal, including hours of
// 46.8 and 126.7 gal that do not fit a three-nibble field at all.
//
// What picks the wide form is not established. In the 88 verified pairs
// every value of 2048 or more is wide and none below it is, and wide values
// run from 2057 to 82115, but that threshold is an observation, not a rule
// taken from the meter.
//
// # Short message (0x21), sent on F2 60 s after the reading message
//
//	7-10  e.g. 68 e6 70 00; the first byte rises by about    unknown
//	      one per 256 s across meters
package frame
