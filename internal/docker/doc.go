// Package docker watches and controls Docker on this machine: whether it
// answers, what its containers use and used, and what can be done with them.
//
// It talks to Docker's API over its unix socket, with the standard library.
// With Colima, Docker runs in a virtual machine and the socket on the Mac is
// carried there over ssh: the socket can be dead while every container still
// runs. So the socket's file, and `colima status`, prove nothing; only an
// answer to a ping does.
package docker
