package registry

func (p *Policy) Known(principal string) bool {
    _, ok := p.grants[principal]
    return ok
}

func (p *Policy) MayRegister(principal string) bool {
    grant, ok := p.grants[principal]
    return ok && len(grant.Register) > 0
}
