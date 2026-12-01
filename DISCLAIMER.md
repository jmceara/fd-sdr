# Disclaimer

*[Português](DISCLAIMER.pt.md)*

**Read this before using the software. By downloading, building, installing or running it you accept
that you do so entirely at your own risk.**

## Software created with artificial intelligence

The source code, tests and documentation of this project were **created with artificial intelligence
tools**, under the direction of the author. AI-generated material can be wrong in ways that look correct:
it may contain defects, security weaknesses, inaccurate documentation or unexpected behaviour that
automated tests and human review did not find. Review the code yourself before relying on it for anything
that matters to you.

## No warranty

The software is provided **"as is" and "as available", without warranty of any kind**, express or implied,
including but not limited to merchantability, fitness for a particular purpose, accuracy, availability,
security and non-infringement. There is no promise of support, fixes or updates.

## Limitation of liability

To the maximum extent permitted by applicable law, **the author and contributors are not liable** for any
direct, indirect, incidental, special, consequential or punitive damage, nor for any loss of data,
revenue, use or equipment, arising from the software or from the inability to use it, even if advised of
the possibility of such damage. You are solely responsible for how you use it and for the consequences.

## Not for aviation or safety use

This is hobby and experimentation software. It is **not certified** and must **never** be used for air
navigation, air traffic control, flight operations, search and rescue, emergency monitoring, or any
decision where failure, delay, missing audio or wrong information could cause injury, death or damage.
Do not rely on it to hear emergency transmissions.

## Legal compliance is your responsibility

Laws about receiving radio signals, listening to, **recording, storing, retransmitting, publishing or
transcribing** communications differ between countries and regions, and some of these acts may be
restricted or forbidden where you are, even when the signal can be received freely. Check the rules that
apply to you, including telecommunications, privacy and data-protection law, and obtain any permission
required. The author does not encourage unlawful use.

## Your equipment and your computer

- The **bias-tee** option puts DC voltage on the antenna connector. Enabling it with equipment that does
  not expect it can **permanently damage** hardware.
- The installation scripts can change your system: install or **remove** packages (including a
  distribution's SDR library and what depends on it), add device rules, blacklist kernel drivers, add
  users to groups. They ask before acting; read what they show before accepting.
- Tools that write to a receiver's EEPROM can leave a device unusable if interrupted.

## Network exposure

The web interface is meant for a trusted network. Do not expose it to the internet without your own
protection (authentication, TLS, firewall). Never publish it with the login disabled.

## Third-party software

SDR libraries, drivers, codecs and external programs used with this software belong to their authors and
have their own licences and risks. They are not part of this project unless listed as such in
`THIRD_PARTY_NOTICES.md`. Product and company names belong to their owners.

## Relationship with the licence

This text complements the [Apache License 2.0](LICENSE), whose sections 7 (Disclaimer of Warranty) and
8 (Limitation of Liability) apply. It does not add restrictions to the rights the licence grants. If you
do not accept these terms of risk, do not use the software.
