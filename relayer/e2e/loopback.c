// Preloaded into the nodes and executors of the private test network that stays up (live.sh): the node has no setting
// for the address of its APIs and listens on every interface. Whatever a program binds to "any" is bound on loopback.
// The harness then checks that nothing of the network listens beyond it (harness/live.go).
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <dlfcn.h>
#include <netinet/in.h>
#include <string.h>
#include <sys/socket.h>

int bind(int fd, const struct sockaddr *address, socklen_t length) {
    static int (*next)(int, const struct sockaddr *, socklen_t);
    if (!next) next = (int (*)(int, const struct sockaddr *, socklen_t))dlsym(RTLD_NEXT, "bind");
    if (address && address->sa_family == AF_INET && length >= sizeof(struct sockaddr_in)) {
        struct sockaddr_in a;
        memcpy(&a, address, sizeof a);
        if (a.sin_addr.s_addr == htonl(INADDR_ANY)) {
            a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
            return next(fd, (const struct sockaddr *)&a, sizeof a);
        }
    }
    if (address && address->sa_family == AF_INET6 && length >= sizeof(struct sockaddr_in6)) {
        struct sockaddr_in6 a;
        memcpy(&a, address, sizeof a);
        const unsigned char *b = a.sin6_addr.s6_addr;
        int any = IN6_IS_ADDR_UNSPECIFIED(&a.sin6_addr);
        if (any || (IN6_IS_ADDR_V4MAPPED(&a.sin6_addr) && !b[12] && !b[13] && !b[14] && !b[15])) {
            int only = 0;
            socklen_t size = sizeof only;
            getsockopt(fd, IPPROTO_IPV6, IPV6_V6ONLY, &only, &size);
            if (any && only)
                a.sin6_addr = in6addr_loopback;
            else
                inet_pton(AF_INET6, "::ffff:127.0.0.1", &a.sin6_addr); // a dual socket goes on taking 127.0.0.1
            return next(fd, (const struct sockaddr *)&a, sizeof a);
        }
    }
    return next(fd, address, length);
}
