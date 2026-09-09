# Third-party notices

## Derived work

This app is derived from **TRMNL for reMarkable** (`trmnl-remarkable`,
https://github.com/usetrmnl/trmnl-remarkable), MIT licensed, copyright (c) 2026
the TRMNL reMarkable contributors. The AppLoad backend protocol implementation,
device detection, front-light control, RTC wake scheduling, image cache, dither,
battery-life test, brightness schedule, the QML settings screens and the
on-device install scripts were taken from that project and adapted to speak the
Tesserae protocol instead of TRMNL's. Its licence:

    MIT License

    Copyright (c) 2026 TRMNL reMarkable contributors

    Permission is hereby granted, free of charge, to any person obtaining a copy
    of this software and associated documentation files (the "Software"), to deal
    in the Software without restriction, including without limitation the rights
    to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
    copies of the Software, and to permit persons to whom the Software is
    furnished to do so, subject to the following conditions:

    The above copyright notice and this permission notice shall be included in all
    copies or substantial portions of the Software.

    THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
    IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
    FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
    AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
    LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
    OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
    SOFTWARE.

## Runtime it interoperates with (not redistributed here)

- **AppLoad** (`asivery/rm-appload`), GPL-3.0. Its backend socket protocol and
  application manifest format are implemented for compatibility. This
  repository does not redistribute AppLoad; install it from its own releases.
- **XOVI** (`asivery/xovi`), LGPL-3.0, and **rm-xovi-extensions**
  (`asivery/rm-xovi-extensions`), GPL-3.0. Same: required on the tablet, not
  redistributed here.

These are separate programs. None of their code is linked into or shipped with
this MIT-licensed app bundle.

## Server

- **Tesserae** (`dmellok/tesserae`), AGPL-3.0-or-later. This app is a client
  of its documented v1 REST device API; the hardware catalog entries under
  `server/hardware/` are contributed to that project under its licence.

## Go modules

- `golang.org/x/image` (BSD-3-Clause): BMP decoding.
