package nfs

import "github.com/AutoByteus/autobyteus-file-server/internal/xdr"

const procedureUnmount = 3

// mount answers the MOUNT protocol: the root handle for the path that carries this connection's token. The door has
// already refused a token used twice; here the path only has to be the one of this stream.
func (s *Server) mount(call xdr.Call, opening Opening) []byte {
	switch call.Procedure {
	case 0, procedureUnmount:
		return xdr.Reply(call.XID).Bytes()
	case xdr.ProcedureMount:
		path := xdr.NewReader(call.Args).String(1024)
		if path != "/"+opening.Token {
			return xdr.Failure(call, statusAccess)
		}
		root, err := s.share.Root()
		if err != nil {
			return xdr.Failure(call, status(err))
		}
		w := xdr.Reply(call.XID)
		w.Uint32(0).Opaque(s.share.Handle(root))
		w.Uint32(1).Uint32(xdr.AuthSys)
		return w.Bytes()
	}
	return xdr.Refuse(call.XID, xdr.ProcedureUnavailable)
}
