/* The one struct cross_net.c needs from macOS's <netinet/if_ether.h>, which zig does not ship. */
#pragma once
#include <sys/types.h>
#include <netinet/in.h>
struct sockaddr_inarp {
    unsigned char  sin_len;
    unsigned char  sin_family;
    unsigned short sin_port;
    struct in_addr sin_addr;
    struct in_addr sin_srcaddr;
    unsigned short sin_tos;
    unsigned short sin_other;
};
