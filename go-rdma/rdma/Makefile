CC = gcc
CFLAGS = -Wall -O2 -fPIC -I.
AR = ar rcs
LDFLAGS = -libverbs -lrdmacm

SRC = rdma.c
OBJ = $(SRC:.c=.o)
LIB = librdma.a

.PHONY: all clean

all: $(LIB)

$(LIB): $(OBJ)
	$(AR) $@ $^

%.o: %.c rdma.h
	$(CC) $(CFLAGS) -c $< -o $@

clean:
	rm -f $(OBJ) $(LIB)
