// Package meter measures where a relayer's time goes, for the end-to-end tests: how long each step, each cycle and each
// part of a status takes, and how many reads each makes and how long one takes, by contract and getter. Only a binary
// built with the tag `faults` can do it, and it does when RELAYER_METER is set, to the seconds between two reports;
// they go to the standard error, one short line of JSON for each name. In a release build nothing of it is there.
package meter
