# ==========================================
# STAGE 1: Build the Go Binary
# ==========================================
FROM golang:1.24-alpine AS builder

# Set the working directory inside the container
WORKDIR /app

# Copy the go.mod file (if you ran 'go mod init loadbalancer')
COPY go.mod ./

# Copy all the Go code into the container
COPY . .

# Compile the application. 
# CGO_ENABLED=0 ensures the binary is fully statically linked (required for Alpine).
RUN CGO_ENABLED=0 GOOS=linux go build -o loadbalancer .

# ==========================================
# STAGE 2: Create the Tiny Production Image
# ==========================================
FROM alpine:latest

WORKDIR /root/

# Copy ONLY the compiled binary from the 'builder' stage above
COPY --from=builder /app/loadbalancer .

# Expose port 8080 to the outside world
EXPOSE 8080

# Run the binary when the container starts
CMD ["./loadbalancer"]