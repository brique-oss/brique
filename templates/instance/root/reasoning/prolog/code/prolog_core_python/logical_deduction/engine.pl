/*  Copyright 2026 Nicolas Cassan
    Licensed under the Apache License, Version 2.0.

    The deductive engine of the Schema logical_deduction (reasoning_prolog.md, section 2.2).

    A fixed, trusted program: the problem never becomes Prolog source. It arrives as data (lists, atoms, integers: Janus passes no
    compound term, and a Python string arrives as an atom, which here is only ever compared, never called), validated by the Python side:
      a constant arrives as [s, Text] or [i, Integer] and is held as s(Text) or i(Integer) (an injective, typed encoding);
      a variable arrives as [v, Name] and becomes a fresh logical variable scoped to its rule or to the query;
      an atom arrives as [Relation, Arguments], a fact as [Relation, Constants], a rule as [Conclusion, Conditions].
    Relation names are values, never predicate names: they cannot meet a built-in. Answers go back the same way: one list of
    [s, Text] / [i, Integer] per projected tuple.
    The knowledge of one call lives in ld_fact/2 and ld_rule/3 and is removed, with the tables, on every path (ld_reset/0).
    holds/2 is tabled: cycles, mutual recursion and a rule without a base fact terminate (the domain is finite: no function symbols).
*/

:- module(ld_engine, [ld_reset/0, ld_build/3, ld_load/2, ld_solve/5]).

:- use_module(library(time)).
:- use_module(library(solution_sequences)).
:- use_module(library(assoc)).
:- use_module(library(apply)).
:- use_module(library(lists)).

:- dynamic ld_fact/2.
:- dynamic ld_rule/3.

:- table holds/2.

%  holds(+Relation, ?Arguments): Arguments is a list of typed constants entailed for Relation.
holds(Relation, Arguments) :-
    ld_fact(Relation, Arguments).
holds(Relation, Arguments) :-
    ld_rule(Relation, Template, Conditions),
    copy_term(Template-Conditions, Arguments-Goals),
    prove(Goals).

prove([]).
prove([atom(Relation, Arguments)|Rest]) :-
    holds(Relation, Arguments),
    prove(Rest).

%  ld_reset: no clause, no table and no answer of a previous call survives.
ld_reset :-
    retractall(ld_fact(_, _)),
    retractall(ld_rule(_, _, _)),
    abolish_all_tables,
    nb_setval(ld_found, []).

%  ld_build(+Facts, +Rules, +Conditions): the terms of a problem are constructed, nothing is asserted and no query is run (validation).
ld_build(Facts, Rules, Conditions) :-
    forall(member([_, Constants], Facts), ( empty_assoc(E0), bind_arguments(Constants, E0, _, _) )),
    forall(member([Conclusion, Body], Rules), ( empty_assoc(E1), bind_atom(Conclusion, E1, S1, _), bind_atoms(Body, S1, _, _) )),
    empty_assoc(E2), bind_atoms(Conditions, E2, _, _).

%  ld_load(+Facts, +Rules): the knowledge of one call. The variables of each rule are made fresh and shared only inside it.
ld_load(Facts, Rules) :-
    ld_reset,
    forall(member([Relation, Constants], Facts),
           ( empty_assoc(Empty), bind_arguments(Constants, Empty, _, Arguments), assertz(ld_fact(Relation, Arguments)) )),
    forall(member([Conclusion, Conditions], Rules),
           ( empty_assoc(Empty),
             bind_atom(Conclusion, Empty, Scope, atom(Relation, Head)),
             bind_atoms(Conditions, Scope, _, Body),
             assertz(ld_rule(Relation, Head, Body)) )).

bind_atoms([], Scope, Scope, []).
bind_atoms([Atom|Atoms], Scope0, Scope, [Bound|Bounds]) :-
    bind_atom(Atom, Scope0, Scope1, Bound),
    bind_atoms(Atoms, Scope1, Scope, Bounds).

bind_atom([Relation, Arguments], Scope0, Scope, atom(Relation, Bound)) :-
    bind_arguments(Arguments, Scope0, Scope, Bound).

bind_arguments([], Scope, Scope, []).
bind_arguments([Argument|Arguments], Scope0, Scope, [Value|Values]) :-
    bind_argument(Argument, Scope0, Scope1, Value),
    bind_arguments(Arguments, Scope1, Scope, Values).

bind_argument([v, Name], Scope0, Scope, Variable) :- !,
    (   get_assoc(Name, Scope0, Variable)
    ->  Scope = Scope0
    ;   put_assoc(Name, Scope0, Variable, Scope)
    ).
bind_argument([s, Text], Scope, Scope, s(Text)) :- !, atom(Text).
bind_argument([i, Number], Scope, Scope, i(Number)) :- integer(Number).

data_value(s(Text), [s, Text]).
data_value(i(Number), [i, Number]).

%  ld_solve(+Conditions, +Returned, +Limit, +Seconds, -Outcome): the distinct projections of the query on the returned variable names,
%  at most Limit + 1 of them (the one more says whether the limit cut the answers). Outcome is [done, Tuples], or [timeout, Tuples] with
%  the tuples found before the deadline (each one sound: a found witness). The deadline holds during the search itself, tables included.
ld_solve(Conditions, Returned, Limit, Seconds, [Status, Tuples]) :-
    empty_assoc(Empty),
    bind_atoms(Conditions, Empty, Scope, Goals),
    maplist(returned_value(Scope), Returned, Projection),
    Wanted is Limit + 1,
    nb_setval(ld_found, []),
    catch(( call_with_time_limit(Seconds,
                forall(limit(Wanted, distinct(Projection, prove(Goals))),
                       ( nb_getval(ld_found, Found0), nb_setval(ld_found, [Projection|Found0]) ))),
            Status = done ),
          time_limit_exceeded,
          Status = timeout),
    nb_getval(ld_found, Reversed),
    nb_setval(ld_found, []),
    reverse(Reversed, Found),
    maplist(maplist(data_value), Found, Tuples).

returned_value(Scope, Name, Value) :-
    get_assoc(Name, Scope, Value).
