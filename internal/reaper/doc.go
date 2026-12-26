// Package reaper ends the access of users whose time has run out. It disables
// them all first, then deletes those whose marker says so, and checks each user
// again just before every change.
package reaper
