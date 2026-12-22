// Package sdr is the root of the FD SDR library: receiver drivers, the
// device manager and the DSP primitives shared by radio receivers such as
// fd-airband. It has no UI and never uses cgo (CGO_ENABLED=0): native
// vendor libraries are loaded at run time.
//
// Sub-packages: driver (interfaces and sample formats), driver/fake (test
// source), driver/native (run-time library loader), the native drivers
// driver/{rtlsdr,airspy,airspyhf,soapy}, the pure-Go sources driver/rtltcp (network)
// and driver/iqfile (recording replay), the device manager device
// (discovery, claims, reconnection), the tool cmd/sdrprobe, the recorder
// cmd/iqrec and the ADS-B receiver cmd/adsbprobe; calib measures a receiver's frequency error and follows its
// drift; adsb receives Mode S and ADS-B at 1090 MHz; plotkit is the spectrum and waterfall of a web interface. See the docs/ folder of the module.
package sdr
