package main

/*
#include <libproc.h>
#include <unistd.h>
#include <sys/socket.h>
#include <sys/un.h>

static int same_user_pid(int fd, char *path) {
	uid_t uid;
	gid_t gid;
	pid_t pid;
	socklen_t len = sizeof(pid);
	if (getpeereid(fd, &uid, &gid) || uid != geteuid() ||
	    getsockopt(fd, SOL_LOCAL, LOCAL_PEERPID, &pid, &len) || pid <= 0 ||
	    proc_pidpath(pid, path, PROC_PIDPATHINFO_MAXSIZE) <= 0) return 0;
	return pid;
}
*/
import "C"

func unixPeer(fd int) (int, string) {
	var path [C.PROC_PIDPATHINFO_MAXSIZE]C.char
	pid := C.same_user_pid(C.int(fd), &path[0])
	return int(pid), C.GoString(&path[0])
}
