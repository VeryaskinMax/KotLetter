package mailcore

import "net/smtp"

func (c credential) bearerResponse() []byte {
	return []byte("user=" + c.Login + "\x01auth=Bearer " + c.Password + "\x01\x01")
}

type oauthIMAP struct{ credential }

func (a oauthIMAP) Start() (string, []byte, error) { return "XOAUTH2", a.bearerResponse(), nil }
func (a oauthIMAP) Next([]byte) ([]byte, error)    { return []byte{}, nil }

type oauthSMTP struct{ credential }

func (a oauthSMTP) Start(s *smtp.ServerInfo) (string, []byte, error) {
	if !s.TLS {
		return "", nil, connectionError
	}
	return "XOAUTH2", a.bearerResponse(), nil
}
func (a oauthSMTP) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return []byte{}, nil
	}
	return nil, nil
}
